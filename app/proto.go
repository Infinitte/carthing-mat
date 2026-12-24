package main

// carthing-ma protocol v2, Car Thing side. It must match byte for byte the
// custom_components/carthing_ma Home Assistant integration in the carthing-ma repo:
//
//	AUTH  HA writes nonce_h(16). We reply nonce_p(8) || tag(8), with
//	      Ks  = HMAC-SHA256(K, "carthing-ma/v2/session" || nonce_h || nonce_p)
//	      tag = HMAC-SHA256(Ks, "P")[:8]
//	CMD   seq(4 BE) || op(1) || arg(1) || HMAC(Ks, "C"||seq||op||arg)[:8]
//	STATE seq(4) || json || HMAC(Ks, "S"||seq||json)[:16], split into chunks
//	      with a one-byte header: 0x01 more chunks follow, 0x00 last chunk.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

const (
	ServiceUUID = "4d410000-6d61-4000-8000-000000000001"
	CmdUUID     = "4d410001-6d61-4000-8000-000000000001"
	StateUUID   = "4d410002-6d61-4000-8000-000000000001"
	AuthUUID    = "4d410003-6d61-4000-8000-000000000001"

	OpPlayPause  = 1
	OpNext       = 2
	OpPrevious   = 3
	OpVolumeUp   = 4
	OpVolumeDown = 5
	OpVolumeSet  = 6
)

var sessionLabel = []byte("carthing-ma/v2/session")

var (
	errNoSession = errors.New("no session with Home Assistant")
	errBadSize   = errors.New("wrong size")
	errBadMAC    = errors.New("bad signature")
	errReplay    = errors.New("replayed message")
)

// ParseKey reads the shared key: 64 hex characters.
func ParseKey(text string) ([]byte, error) {
	key, err := hex.DecodeString(strings.TrimSpace(text))
	if err != nil || len(key) != 32 {
		return nil, errors.New("the key must be 64 hex characters (32 bytes)")
	}
	return key, nil
}

func mac(key []byte, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// Session holds the protocol state. It is not safe for concurrent use:
// callers must serialize access.
type Session struct {
	key     []byte
	session []byte
	txSeq   uint32
	rxSeq   uint32
	buf     []byte
	rand    io.Reader
}

func NewSession(key []byte) *Session {
	return &Session{key: key, rand: rand.Reader}
}

func (s *Session) Active() bool { return s.session != nil }

// Auth handles HA's write to AUTH and returns the notification to send back.
func (s *Session) Auth(nonceH []byte) ([]byte, error) {
	if len(nonceH) != 16 {
		return nil, errBadSize
	}
	nonceP := make([]byte, 8)
	if _, err := io.ReadFull(s.rand, nonceP); err != nil {
		return nil, err
	}
	s.session = mac(s.key, sessionLabel, nonceH, nonceP)
	s.txSeq, s.rxSeq, s.buf = 0, 0, nil
	return append(nonceP, mac(s.session, []byte("P"))[:8]...), nil
}

// Command builds the CMD notification for a command.
func (s *Session) Command(op, arg byte) ([]byte, error) {
	if s.session == nil {
		return nil, errNoSession
	}
	s.txSeq++
	body := make([]byte, 6)
	binary.BigEndian.PutUint32(body, s.txSeq)
	body[4], body[5] = op, arg
	return append(body, mac(s.session, []byte("C"), body)[:8]...), nil
}

// StateChunk handles one chunk written to STATE. On the last chunk it returns
// the verified JSON; before that it returns nil and no error.
func (s *Session) StateChunk(chunk []byte) ([]byte, error) {
	if len(chunk) == 0 {
		return nil, nil
	}
	s.buf = append(s.buf, chunk[1:]...)
	if chunk[0] != 0x00 {
		return nil, nil
	}
	msg := s.buf
	s.buf = nil
	if s.session == nil {
		return nil, errNoSession
	}
	if len(msg) < 20 {
		return nil, errBadSize
	}
	seqRaw, data, tag := msg[:4], msg[4:len(msg)-16], msg[len(msg)-16:]
	if !hmac.Equal(mac(s.session, []byte("S"), seqRaw, data)[:16], tag) {
		return nil, errBadMAC
	}
	seq := binary.BigEndian.Uint32(seqRaw)
	if seq <= s.rxSeq {
		return nil, errReplay
	}
	s.rxSeq = seq
	return data, nil
}
