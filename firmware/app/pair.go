package main

// Pairing (protocol v3), Car Thing side. Numeric comparison in the style of
// Bluetooth LE Secure Connections: X25519 plus a commitment, so an attacker in
// the middle gets a single guess (1 in 1,000,000) per pairing attempt.
// Messages travel on the PAIR characteristic, framed like STATE (one header
// byte per chunk: 0x01 more chunks follow, 0x00 last chunk).
//
//	HA -> CT  0x01 START      pk_h(32)
//	CT -> HA  0x02 COMMIT     pk_c(32) || C(16)
//	                          C = SHA256("carthing-ma/v3/commit" || pk_c || pk_h || n_c)[:16]
//	HA -> CT  0x03 NONCE_H    n_h(16)
//	CT -> HA  0x04 NONCE_C    n_c(16)           (HA checks C)
//	both      T    = pk_h || pk_c || n_h || n_c
//	          code = uint32(SHA256("carthing-ma/v3/code" || T)[:4]) % 1000000
//	          key  = HMAC-SHA256(X25519(...), "carthing-ma/v3/key" || T)
//	the user checks that both screens show the same code and confirms on both
//	HA -> CT  0x05 CONFIRM_H  HMAC(key, "carthing-ma/v3/confirm-ha" || T)[:16]
//	CT -> HA  0x06 CONFIRM_C  HMAC(key, "carthing-ma/v3/confirm-ct" || T)[:16]
//	CT -> HA  0x7f ERROR      reason(1)
//
// Reading PAIR returns one status byte: 0x01 ready to pair, 0x00 already paired.

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const PairUUID = "4d410004-6d61-4000-8000-000000000001"

const (
	msgStart    = 0x01
	msgCommit   = 0x02
	msgNonceH   = 0x03
	msgNonceC   = 0x04
	msgConfirmH = 0x05
	msgConfirmC = 0x06
	msgError    = 0x7f

	errAlreadyPaired = 0x01
	errProtocol      = 0x02
	errBadConfirm    = 0x03

	StatusPaired   = 0x00
	StatusPairable = 0x01
)

var (
	labelCommit    = []byte("carthing-ma/v3/commit")
	labelCode      = []byte("carthing-ma/v3/code")
	labelKey       = []byte("carthing-ma/v3/key")
	labelConfirmHA = []byte("carthing-ma/v3/confirm-ha")
	labelConfirmCT = []byte("carthing-ma/v3/confirm-ct")
)

func sum256(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// Pairer runs one pairing attempt on the Car Thing. Not safe for concurrent use.
type Pairer struct {
	rand io.Reader

	priv *ecdh.PrivateKey
	pkH  []byte
	pkC  []byte
	nH   []byte
	nC   []byte

	transcript []byte
	key        []byte
	code       string

	accepted  bool   // the user confirmed on the Car Thing
	confirmed []byte // HA's CONFIRM_H, once it arrives
}

func NewPairer() *Pairer { return &Pairer{rand: rand.Reader} }

// Code is the 6-digit code to show, once both nonces are known.
func (p *Pairer) Code() string { return p.code }

func errorMsg(reason byte) []byte { return []byte{msgError, reason} }

// Handle processes a message from HA. It returns the reply to notify (if any)
// and, when pairing completes, the new long-term key.
func (p *Pairer) Handle(msg []byte) (reply []byte, key []byte, err error) {
	if len(msg) == 0 {
		return errorMsg(errProtocol), nil, errBadSize
	}
	switch msg[0] {
	case msgStart:
		if len(msg) != 33 {
			return errorMsg(errProtocol), nil, errBadSize
		}
		*p = Pairer{rand: p.rand} // START always begins a fresh attempt
		p.pkH = append([]byte(nil), msg[1:]...)
		// Read the scalar ourselves (GenerateKey may ignore the reader), so
		// tests can inject fixed randomness.
		scalar := make([]byte, 32)
		if _, err = io.ReadFull(p.rand, scalar); err != nil {
			return errorMsg(errProtocol), nil, err
		}
		if p.priv, err = ecdh.X25519().NewPrivateKey(scalar); err != nil {
			return errorMsg(errProtocol), nil, err
		}
		p.pkC = p.priv.PublicKey().Bytes()
		p.nC = make([]byte, 16)
		if _, err = io.ReadFull(p.rand, p.nC); err != nil {
			return errorMsg(errProtocol), nil, err
		}
		commit := sum256(labelCommit, p.pkC, p.pkH, p.nC)[:16]
		return append(append([]byte{msgCommit}, p.pkC...), commit...), nil, nil

	case msgNonceH:
		if p.priv == nil || p.nH != nil || len(msg) != 17 {
			return errorMsg(errProtocol), nil, errors.New("unexpected NONCE_H")
		}
		p.nH = append([]byte(nil), msg[1:]...)
		peer, err := ecdh.X25519().NewPublicKey(p.pkH)
		if err != nil {
			return errorMsg(errProtocol), nil, err
		}
		shared, err := p.priv.ECDH(peer)
		if err != nil { // low-order point
			return errorMsg(errProtocol), nil, err
		}
		p.transcript = append(append(append(append([]byte(nil), p.pkH...), p.pkC...), p.nH...), p.nC...)
		p.key = mac(shared, labelKey, p.transcript)
		p.code = fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum256(labelCode, p.transcript)[:4])%1000000)
		return append([]byte{msgNonceC}, p.nC...), nil, nil

	case msgConfirmH:
		if p.key == nil || len(msg) != 17 {
			return errorMsg(errProtocol), nil, errors.New("unexpected CONFIRM_H")
		}
		if !hmac.Equal(mac(p.key, labelConfirmHA, p.transcript)[:16], msg[1:]) {
			return errorMsg(errBadConfirm), nil, errBadMAC
		}
		p.confirmed = msg[1:]
		return p.finish()
	}
	return errorMsg(errProtocol), nil, fmt.Errorf("unknown pairing message 0x%02x", msg[0])
}

// Accept records the user's confirmation on the Car Thing. If HA already
// confirmed, it completes the pairing.
func (p *Pairer) Accept() (reply []byte, key []byte, err error) {
	if p.code == "" {
		return nil, nil, errors.New("no code to accept")
	}
	p.accepted = true
	return p.finish()
}

func (p *Pairer) finish() ([]byte, []byte, error) {
	if !p.accepted || p.confirmed == nil {
		return nil, nil, nil // waiting for the other confirmation
	}
	reply := append([]byte{msgConfirmC}, mac(p.key, labelConfirmCT, p.transcript)[:16]...)
	return reply, p.key, nil
}

// Frame splits a message into chunks of at most size bytes, header included.
func Frame(msg []byte, size int) [][]byte {
	step := size - 1
	var out [][]byte
	for i := 0; i < len(msg); i += step {
		end := min(i+step, len(msg))
		flag := byte(0x01)
		if end == len(msg) {
			flag = 0x00
		}
		out = append(out, append([]byte{flag}, msg[i:end]...))
	}
	return out
}

// Reassembler joins framed chunks back into messages.
type Reassembler struct{ buf []byte }

// Add returns the full message on its last chunk, nil before that.
func (r *Reassembler) Add(chunk []byte) []byte {
	if len(chunk) == 0 {
		return nil
	}
	r.buf = append(r.buf, chunk[1:]...)
	if chunk[0] != 0x00 {
		return nil
	}
	msg := r.buf
	r.buf = nil
	return msg
}
