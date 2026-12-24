package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"testing"
)

// Vectors produced by running the real Home Assistant integration
// (custom_components/carthing_ma) with key 00..1f, nonce_h = 0x11 x16 and
// nonce_p = 0x22 x8. HA accepted REPLY and CMD, and produced the STATE chunks.
const (
	vecReply = "222222222222222251f384b82d96a74d"
	vecCmd   = "000000010637d7e8c989cb2378a0" // seq 1, volume_set 55
)

var vecState = []string{
	"01000000017b2273223a22706c6179696e67222c",
	"012274223a2243616e6369c3b36e20c3b1222c22",
	"0161223a2241727469737461222c2276223a302e",
	"0034327dc5675a9da445e2da98b3dc01c58ee3fa",
}

func testSession(t *testing.T) *Session {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	s := NewSession(key)
	s.rand = bytes.NewReader(bytes.Repeat([]byte{0x22}, 8))
	reply, err := s.Auth(bytes.Repeat([]byte{0x11}, 16))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(reply); got != vecReply {
		t.Fatalf("AUTH = %s, HA expects %s", got, vecReply)
	}
	return s
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCommandMatchesHomeAssistant(t *testing.T) {
	s := testSession(t)
	pkt, err := s.Command(OpVolumeSet, 55)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(pkt); got != vecCmd {
		t.Fatalf("CMD = %s, HA expects %s", got, vecCmd)
	}
	if len(pkt) > 20 {
		t.Fatalf("CMD is %d bytes, does not fit an MTU of 23", len(pkt))
	}
}

func TestStateFromHomeAssistant(t *testing.T) {
	s := testSession(t)
	var data []byte
	for i, c := range vecState {
		out, err := s.StateChunk(unhex(t, c))
		if err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
		if out != nil {
			data = out
		}
	}
	var st PlayerState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	want := PlayerState{State: "playing", Title: "Canción ñ", Artist: "Artista", Volume: 0.42}
	if st != want {
		t.Fatalf("state = %+v, want %+v", st, want)
	}

	// The same message again is a replay and is dropped.
	var err error
	for _, c := range vecState {
		_, err = s.StateChunk(unhex(t, c))
	}
	if err != errReplay {
		t.Fatalf("replay: err = %v, want errReplay", err)
	}
}

func TestStateRejectsTampering(t *testing.T) {
	s := testSession(t)
	last := unhex(t, vecState[3])
	last[len(last)-1] ^= 1
	for _, c := range vecState[:3] {
		if _, err := s.StateChunk(unhex(t, c)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.StateChunk(last); err != errBadMAC {
		t.Fatalf("err = %v, want errBadMAC", err)
	}
}

func TestNothingBeforeAuth(t *testing.T) {
	s := NewSession(make([]byte, 32))
	if _, err := s.Command(OpPlayPause, 0); err != errNoSession {
		t.Fatalf("Command without session: err = %v", err)
	}
	if _, err := s.StateChunk(unhex(t, vecState[3])); err != errNoSession {
		t.Fatalf("StateChunk without session: err = %v", err)
	}
}
