package main

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// Vectors produced by running the real Home Assistant bridge
// (custom_components/carthing_ma/bridge.py) with key 00..1f, nonce_h 0x11 x16,
// nonce_p 0x22 x8 and an MTU of 23. HA wrote a state message and an art
// message, and accepted vecCmd as {"op":"next"}.
const (
	vecReply = "222222222222222251f384b82d96a74d"
	vecState = "0100000001017b2273223a22706c6179696e6722,012c2274223a2243616e6369c3b36e20c3b1227d,0014172be4f3a84b6e1f5db6965cc1c71f"
	vecArt   = "01000000020300000007ffd84a50454744415441,00ffd95c35fbed97150fce8a6b72b755964f9e"
	vecCmd   = "01000000017b226f70223a226e657874227da5ff,00a830e4abfdd8739c1084dfc80915"
)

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

// openAll feeds comma-separated hex chunks and returns the last body.
func openAll(t *testing.T, s *Session, chunks string) ([]byte, error) {
	t.Helper()
	var body []byte
	for _, c := range strings.Split(chunks, ",") {
		out, err := s.Open(unhex(t, c))
		if err != nil {
			return nil, err
		}
		if out != nil {
			body = out
		}
	}
	return body, nil
}

func TestOpenFromHomeAssistant(t *testing.T) {
	s := testSession(t)
	body, err := openAll(t, s, vecState)
	if err != nil {
		t.Fatal(err)
	}
	if body[0] != KindState || string(body[1:]) != `{"s":"playing","t":"Canción ñ"}` {
		t.Fatalf("state body = %q", body)
	}
	body, err = openAll(t, s, vecArt)
	if err != nil {
		t.Fatal(err)
	}
	if body[0] != KindArt || !bytes.Equal(body[1:], append([]byte{0, 0, 0, 7}, []byte("\xff\xd8JPEGDATA\xff\xd9")...)) {
		t.Fatalf("art body = %x", body)
	}
}

func TestSealMatchesHomeAssistant(t *testing.T) {
	s := testSession(t)
	msg, err := s.Seal([]byte(`{"op":"next"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range Frame(msg, maxChunk) {
		got = append(got, hex.EncodeToString(c))
	}
	if strings.Join(got, ",") != vecCmd {
		t.Fatalf("CMD = %s, HA expects %s", strings.Join(got, ","), vecCmd)
	}
}

func TestOpenRejectsReplayAndTampering(t *testing.T) {
	s := testSession(t)
	if _, err := openAll(t, s, vecState); err != nil {
		t.Fatal(err)
	}
	if _, err := openAll(t, s, vecState); err != errReplay {
		t.Fatalf("replay: err = %v, want errReplay", err)
	}
	s = testSession(t)
	bad := strings.Replace(vecState, "c71f", "c71e", 1)
	if _, err := openAll(t, s, bad); err != errBadMAC {
		t.Fatalf("tampered: err = %v, want errBadMAC", err)
	}
}

func TestNothingBeforeAuth(t *testing.T) {
	s := NewSession(make([]byte, 32))
	if _, err := s.Seal([]byte(`{"op":"next"}`)); err != errNoSession {
		t.Fatalf("Seal without session: err = %v", err)
	}
	if _, err := openAll(t, s, vecState); err != errNoSession {
		t.Fatalf("Open without session: err = %v", err)
	}
}
