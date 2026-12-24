package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// Vectors from the Home Assistant side (custom_components/carthing_ma/pairing.py)
// with HA scalar 0x01 x32 and n_h 0x02 x16. The Car Thing uses scalar
// 0x03 x32 and n_c 0x04 x16.
const (
	pvStart    = "01a4e09292b651c278b9772c569f5fa9bb13d906b46ab68c9df9dc2b4409f8a209"
	pvCommit   = "025dfedd3b6bd47f6fa28ee15d969d5bb0ea53774d488bdaf9df1c6e0124b3ef22cf952a93aac78f3cce291184a94e00ca"
	pvNonceH   = "0302020202020202020202020202020202"
	pvNonceC   = "0404040404040404040404040404040404"
	pvConfirmH = "0501083a96f310c9e963149c1cf07d33d7"
	pvConfirmC = "06a8b3af8c78a24441fc50f698213bd804"
	pvKey      = "b878476858da03ec7b11b1a5e1adff2dbefdf5a9f3fb9e87405f104d929152c9"
	pvCode     = "838728"
)

func fixedPairer() *Pairer {
	p := NewPairer()
	p.rand = bytes.NewReader(append(bytes.Repeat([]byte{0x03}, 32), bytes.Repeat([]byte{0x04}, 16)...))
	return p
}

func mustHandle(t *testing.T, p *Pairer, msgHex string) ([]byte, []byte) {
	t.Helper()
	reply, key, err := p.Handle(unhex(t, msgHex))
	if err != nil {
		t.Fatalf("Handle(%s...): %v", msgHex[:2], err)
	}
	return reply, key
}

func TestPairingMatchesHomeAssistant(t *testing.T) {
	p := fixedPairer()
	if reply, _ := mustHandle(t, p, pvStart); hex.EncodeToString(reply) != pvCommit {
		t.Fatalf("COMMIT = %x", reply)
	}
	if reply, _ := mustHandle(t, p, pvNonceH); hex.EncodeToString(reply) != pvNonceC {
		t.Fatalf("NONCE_C = %x", reply)
	}
	if p.Code() != pvCode {
		t.Fatalf("code = %s, HA shows %s", p.Code(), pvCode)
	}
	// HA confirms first: nothing happens until the user accepts on the Car Thing.
	if reply, key := mustHandle(t, p, pvConfirmH); reply != nil || key != nil {
		t.Fatal("paired before the user accepted on the Car Thing")
	}
	reply, key, err := p.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(reply) != pvConfirmC || hex.EncodeToString(key) != pvKey {
		t.Fatalf("CONFIRM_C = %x key = %x", reply, key)
	}
}

func TestPairingAcceptFirst(t *testing.T) {
	p := fixedPairer()
	mustHandle(t, p, pvStart)
	mustHandle(t, p, pvNonceH)
	if reply, key, _ := p.Accept(); reply != nil || key != nil {
		t.Fatal("paired before HA confirmed")
	}
	reply, key := mustHandle(t, p, pvConfirmH)
	if hex.EncodeToString(reply) != pvConfirmC || hex.EncodeToString(key) != pvKey {
		t.Fatalf("CONFIRM_C = %x key = %x", reply, key)
	}
}

func TestPairingRejectsBadConfirm(t *testing.T) {
	p := fixedPairer()
	mustHandle(t, p, pvStart)
	mustHandle(t, p, pvNonceH)
	bad := unhex(t, pvConfirmH)
	bad[5] ^= 1
	reply, key, err := p.Handle(bad)
	if err == nil || key != nil || reply[0] != msgError {
		t.Fatalf("bad CONFIRM_H accepted: reply %x key %x err %v", reply, key, err)
	}
}

func TestPairingRejectsOutOfOrder(t *testing.T) {
	p := fixedPairer()
	if _, _, err := p.Handle(unhex(t, pvNonceH)); err == nil {
		t.Fatal("NONCE_H accepted before START")
	}
	if _, _, err := p.Accept(); err == nil {
		t.Fatal("Accept worked without a code")
	}
}

func TestFraming(t *testing.T) {
	msg := unhex(t, pvCommit)
	var r Reassembler
	var got []byte
	for _, c := range Frame(msg, 20) {
		if len(c) > 20 {
			t.Fatalf("chunk of %d bytes", len(c))
		}
		got = r.Add(c)
	}
	if !bytes.Equal(got, msg) {
		t.Fatalf("round trip = %x", got)
	}
}
