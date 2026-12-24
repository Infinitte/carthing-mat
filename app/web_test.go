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
	hub, err := NewHub(path)
	if err != nil {
		t.Fatal(err)
	}
	radio := &fakeRadio{}
	hub.SetRadio(radio)
	return hub, radio, path
}

func TestWebServesUI(t *testing.T) {
	hub, _, _ := newTestHub(t, nil)
	srv := httptest.NewServer(NewWebHandler(hub))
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
	srv := httptest.NewServer(NewWebHandler(hub))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/cmd?op=1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || len(radio.sent) != 0 {
		t.Fatalf("POST /cmd without session = %d, sent %v", resp.StatusCode, radio.sent)
	}
	resp, _ = http.Post(srv.URL+"/cmd?op=9", "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /cmd op=9 = %d", resp.StatusCode)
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
	srv := httptest.NewServer(NewWebHandler(hub))
	defer srv.Close()
	next := events(t, srv.URL)
	if l := next(); !strings.Contains(l, `"mode":"paired"`) || !strings.Contains(l, `"linked":false`) {
		t.Fatalf("first event = %s", l)
	}
	hub.OnAuth(make([]byte, 16))
	if l := next(); !strings.Contains(l, `"linked":true`) {
		t.Fatalf("event after AUTH = %s", l)
	}
	if !hub.Send(OpNext, 0) || len(radio.sent) != 2 || !strings.HasPrefix(radio.sent[1], CmdUUID) {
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
	srv := httptest.NewServer(NewWebHandler(hub))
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
