package main

// carthing-ma session protocol v4, Car Thing side. It must match byte for byte
// custom_components/carthing_ma/bridge.py at the root of this repo.
//
//	AUTH  HA writes nonce_h(16). We reply nonce_p(8) || tag(8), with
//	      Ks  = HMAC-SHA256(K, "carthing-ma/v2/session" || nonce_h || nonce_p)
//	      tag = HMAC-SHA256(Ks, "P")[:8]
//	Then both sides exchange framed messages (see Frame): HA writes them to
//	STATE, the Car Thing notifies them on CMD. Each message is
//	      seq(4 BE) || body || HMAC(Ks, dir || seq || body)[:16]
//	with dir "S" for HA -> Car Thing and "C" for Car Thing -> HA. seq starts
//	at 1 per session in each direction and must always increase.
//	HA -> Car Thing body: kind(1) || content, see the Kind constants.
//	Car Thing -> HA body: a JSON command such as {"op":"next"}.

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
)

// Protocol is the session protocol this firmware speaks. HA tells us the
// minimum it needs (PlayerState.Need); if that is higher, the UI asks the
// user to update the firmware.
//
//	4  framed messages, state, lists, art
//	5  hello: the Car Thing reports its firmware, protocol and features
//	6  art cache by id, KindPlayers (all players and the next track) for
//	   instant feedback when switching player or track
const Protocol = 6

// Features lists what this firmware can show, so a newer integration can
// leave out what an older firmware does not support.
var Features = []string{"art", "list", "presets", "clock", "playlist", "shuffle", "players", "artcache", "prefetch"}

// Kinds of messages from HA.
const (
	KindState   = 0x01 // JSON PlayerState
	KindList    = 0x02 // JSON MediaList
	KindArt     = 0x03 // art_id(4 BE) || JPEG, kept in an ArtCache
	KindPlayers = 0x04 // JSON Overview: every player and the next track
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
	rx      Reassembler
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
	s.txSeq, s.rxSeq, s.rx = 0, 0, Reassembler{}
	return append(nonceP, mac(s.session, []byte("P"))[:8]...), nil
}

// Seal builds the message for a body sent to HA. Frame it before notifying.
func (s *Session) Seal(body []byte) ([]byte, error) {
	if s.session == nil {
		return nil, errNoSession
	}
	s.txSeq++
	seq := make([]byte, 4)
	binary.BigEndian.PutUint32(seq, s.txSeq)
	msg := append(seq, body...)
	return append(msg, mac(s.session, []byte("C"), seq, body)[:16]...), nil
}

// Open processes one chunk written to STATE. On the last chunk of a message
// it returns the verified body; before that it returns nil and no error.
func (s *Session) Open(chunk []byte) ([]byte, error) {
	msg := s.rx.Add(chunk)
	if msg == nil {
		return nil, nil
	}
	if s.session == nil {
		return nil, errNoSession
	}
	if len(msg) < 4+1+16 {
		return nil, errBadSize
	}
	seqRaw, body, tag := msg[:4], msg[4:len(msg)-16], msg[len(msg)-16:]
	if !hmac.Equal(mac(s.session, []byte("S"), seqRaw, body)[:16], tag) {
		return nil, errBadMAC
	}
	seq := binary.BigEndian.Uint32(seqRaw)
	if seq <= s.rxSeq {
		return nil, errReplay
	}
	s.rxSeq = seq
	return body, nil
}
