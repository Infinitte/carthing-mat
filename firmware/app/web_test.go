package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeRadio struct{ sent []string }

func (f *fakeRadio) Notify(uuid string, data []byte) error {
	f.sent = append(f.sent, uuid+":"+hex.EncodeToString(data))
	return nil
}

func newTestHub(t *testing.T, key []byte) (*Hub, *fakeRadio, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "carthing-ma", "key")
	if key != nil {
		if err := saveKey(path, key); err != nil {
			t.Fatal(err)
		}
	}
	hub, err := NewHub(path, "v9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	radio := &fakeRadio{}
	hub.SetRadio(radio)
	return hub, radio, path
}

func TestWebServesUI(t *testing.T) {
	hub, _, _ := newTestHub(t, nil)
	srv := httptest.NewServer(NewWebHandler(hub, fakeSystem{}))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestCommandWithoutSession(t *testing.T) {
	hub, radio, _ := newTestHub(t, make([]byte, 32))
	srv := httptest.NewServer(NewWebHandler(hub, fakeSystem{}))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/cmd", "application/json", strings.NewReader(`{"op":"play_pause"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || len(radio.sent) != 0 {
		t.Fatalf("POST /cmd without session = %d, sent %v", resp.StatusCode, radio.sent)
	}
	for _, bad := range []string{`{"op":"format_disk"}`, `{"op":"volume_set","v":150}`, `{"op":"preset_play","n":5}`, `not json`} {
		resp, _ = http.Post(srv.URL+"/cmd", "application/json", strings.NewReader(bad))
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST /cmd %s = %d", bad, resp.StatusCode)
		}
	}
}

func events(t *testing.T, url string) func() string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	lines := bufio.NewScanner(resp.Body)
	return func() string {
		for lines.Scan() {
			if l := lines.Text(); strings.HasPrefix(l, "data: ") {
				return l
			}
		}
		t.Fatal("event stream ended")
		return ""
	}
}

func TestEventsAfterAuth(t *testing.T) {
	hub, radio, _ := newTestHub(t, make([]byte, 32))
	srv := httptest.NewServer(NewWebHandler(hub, fakeSystem{}))
	defer srv.Close()
	next := events(t, srv.URL)
	if l := next(); !strings.Contains(l, `"mode":"paired"`) || !strings.Contains(l, `"linked":false`) {
		t.Fatalf("first event = %s", l)
	}
	hub.OnAuth(make([]byte, 16))
	if l := next(); !strings.Contains(l, `"linked":true`) {
		t.Fatalf("event after AUTH = %s", l)
	}
	if !hub.Send([]byte(`{"op":"next"}`)) || len(radio.sent) < 2 || !strings.HasPrefix(radio.sent[1], CmdUUID) {
		t.Fatalf("notifications = %v", radio.sent)
	}
}

// feed writes a pairing message to the hub the way BLE delivers it.
func feed(t *testing.T, hub *Hub, msgHex string) {
	t.Helper()
	for _, c := range Frame(unhex(t, msgHex), maxChunk) {
		hub.OnPair(c)
	}
}

// pairReplies reassembles what the hub notified on PAIR.
func pairReplies(radio *fakeRadio) []string {
	var r Reassembler
	var out []string
	for _, s := range radio.sent {
		uuid, data, _ := strings.Cut(s, ":")
		if uuid != PairUUID {
			continue
		}
		b, _ := hex.DecodeString(data)
		if msg := r.Add(b); msg != nil {
			out = append(out, hex.EncodeToString(msg))
		}
	}
	return out
}

func TestHubPairingFlow(t *testing.T) {
	hub, radio, path := newTestHub(t, nil)
	hub.pairer = fixedPairer()
	srv := httptest.NewServer(NewWebHandler(hub, fakeSystem{}))
	defer srv.Close()
	next := events(t, srv.URL)
	if l := next(); !strings.Contains(l, `"mode":"unpaired"`) {
		t.Fatalf("first event = %s", l)
	}
	if s := hub.PairStatus(); s[0] != StatusPairable {
		t.Fatalf("PAIR status = %x", s)
	}

	feed(t, hub, pvStart)
	feed(t, hub, pvNonceH)
	if l := next(); !strings.Contains(l, `"mode":"confirm"`) || !strings.Contains(l, `"code":"`+pvCode+`"`) {
		t.Fatalf("event after NONCE_H = %s", l)
	}
	feed(t, hub, pvConfirmH)
	resp, err := http.Post(srv.URL+"/pair/accept", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST /pair/accept = %d", resp.StatusCode)
	}

	got := pairReplies(radio)
	want := []string{pvCommit, pvNonceC, pvConfirmC}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("PAIR replies = %v, want %v", got, want)
	}
	stored, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(stored)) != pvKey {
		t.Fatalf("stored key = %q (%v)", stored, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %v", info.Mode().Perm())
	}
	if s := hub.PairStatus(); s[0] != StatusPaired {
		t.Fatalf("PAIR status after pairing = %x", s)
	}

	// A second START is refused while paired.
	feed(t, hub, pvStart)
	if got := pairReplies(radio); got[len(got)-1] != "7f01" {
		t.Fatalf("START while paired answered %v", got[len(got)-1])
	}

	// Forget goes back to pairing mode and deletes the key.
	resp, _ = http.Post(srv.URL+"/pair/forget", "", nil)
	resp.Body.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) || hub.Paired() {
		t.Fatalf("key still there after forget: %v", err)
	}
}

func TestHubBadConfirmEndsAttempt(t *testing.T) {
	hub, radio, path := newTestHub(t, nil)
	hub.pairer = fixedPairer()
	feed(t, hub, pvStart)
	feed(t, hub, pvNonceH)
	bad := unhex(t, pvConfirmH)
	bad[3] ^= 1
	feed(t, hub, hex.EncodeToString(bad))
	if err := hub.Accept(); err == nil {
		t.Fatal("Accept worked after a failed confirmation")
	}
	if got := pairReplies(radio); got[len(got)-1] != "7f03" {
		t.Fatalf("bad CONFIRM_H answered %v", got[len(got)-1])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a key was stored after a failed confirmation")
	}
}

type fakeSystem struct{}

func (fakeSystem) Reboot() error   { return nil }
func (fakeSystem) PowerOff() error { return nil }

func TestCommandValidation(t *testing.T) {
	five, big, one := 5, 200, 1
	cases := []struct {
		cmd Command
		ok  bool
	}{
		{Command{Op: "next"}, true},
		{Command{Op: "shuffle"}, true},
		{Command{Op: "player", Dir: &one}, true},
		{Command{Op: "player", Dir: &five}, false},
		{Command{Op: "player"}, false},
		{Command{Op: "next", N: &five}, true}, // extra fields are dropped
		{Command{Op: "preset_save", N: &five}, false},
		{Command{Op: "volume_set", V: &big}, false},
		{Command{Op: "list"}, false},
		{Command{Op: "reboot"}, false},
	}
	for _, c := range cases {
		err := c.cmd.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%+v: err = %v", c.cmd, err)
		}
	}
	cmd := Command{Op: "next", N: &five}
	_ = cmd.Validate()
	if cmd.N != nil {
		t.Error("extra field kept")
	}
}

func TestArtServedFromState(t *testing.T) {
	hub, _, _ := newTestHub(t, make([]byte, 32))
	srv := httptest.NewServer(NewWebHandler(hub, fakeSystem{}))
	defer srv.Close()
	hub.mu.Lock()
	hub.art.Put(7, []byte("jpeg"))
	hub.mu.Unlock()
	resp, err := http.Get(srv.URL + "/art?id=7")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("GET /art?id=7 = %d", resp.StatusCode)
	}
	resp, _ = http.Get(srv.URL + "/art?id=6")
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /art?id=6 = %d", resp.StatusCode)
	}
}

// haSeal builds a message the way bridge.py does (direction "S").
func haSeal(ks []byte, seq uint32, body []byte) []byte {
	s := []byte{byte(seq >> 24), byte(seq >> 16), byte(seq >> 8), byte(seq)}
	msg := append(append([]byte(nil), s...), body...)
	return append(msg, mac(ks, []byte("S"), s, body)[:16]...)
}

func TestHelloAfterFirstMessage(t *testing.T) {
	hub, radio, _ := newTestHub(t, make([]byte, 32))
	hub.OnAuth(make([]byte, 16))
	ks := hub.session.session
	state := haSeal(ks, 1, append([]byte{KindState}, []byte(`{"s":"paused","proto":5,"need":4}`)...))
	for _, c := range Frame(state, maxChunk) {
		hub.OnState(c)
	}
	var r Reassembler
	var hello []byte
	for _, s := range radio.sent {
		uuid, data, _ := strings.Cut(s, ":")
		if uuid != CmdUUID {
			continue
		}
		b, _ := hex.DecodeString(data)
		if msg := r.Add(b); msg != nil {
			hello = msg
		}
	}
	if hello == nil {
		t.Fatal("no hello sent")
	}
	body := hello[4 : len(hello)-16]
	if !strings.Contains(string(body), `"op":"hello"`) || !strings.Contains(string(body), `"fw":"v9.9.9"`) ||
		!strings.Contains(string(body), `"proto":6`) || !strings.Contains(string(body), `"art_cache":16`) {
		t.Fatalf("hello = %s", body)
	}
	// Only once per session.
	n := len(radio.sent)
	for _, c := range Frame(haSeal(ks, 2, append([]byte{KindState}, []byte(`{"s":"playing"}`)...)), maxChunk) {
		hub.OnState(c)
	}
	if len(radio.sent) != n {
		t.Fatal("hello sent twice")
	}
	if hub.view.Player.Need != 0 || hub.view.Firmware != "v9.9.9" || hub.view.Protocol != Protocol {
		t.Fatalf("view = %+v", hub.view)
	}
}

func TestOverviewAndArtCache(t *testing.T) {
	hub, _, _ := newTestHub(t, make([]byte, 32))
	hub.OnAuth(make([]byte, 16))
	ks := hub.session.session
	send := func(seq uint32, kind byte, content []byte) {
		for _, c := range Frame(haSeal(ks, seq, append([]byte{kind}, content...)), maxChunk) {
			hub.OnState(c)
		}
	}
	send(1, KindArt, append([]byte{0, 0, 0, 9}, []byte("jpeg9")...))
	send(2, KindArt, append([]byte{0, 0, 0, 8}, []byte("jpeg8")...))
	send(3, KindPlayers, []byte(`{"players":[{"n":"Kitchen","s":"playing","t":"A","art":9},{"n":"Office","s":"paused"}],"next":{"t":"B","art":8}}`))
	if string(hub.Art(9)) != "jpeg9" || string(hub.Art(8)) != "jpeg8" {
		t.Fatal("covers not cached")
	}
	ov := hub.view.Overview
	if ov == nil || len(ov.Players) != 2 || ov.Players[0].ArtID != 9 || ov.Next == nil || ov.Next.ArtID != 8 {
		t.Fatalf("overview = %+v", ov)
	}
}
