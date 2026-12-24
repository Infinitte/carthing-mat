package main

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebServesUI(t *testing.T) {
	srv := httptest.NewServer(NewWebHandler(NewHub(NewSession(make([]byte, 32)))))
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
	hub := NewHub(NewSession(make([]byte, 32)))
	hub.notify = func(string, []byte) error { t.Fatal("should not notify"); return nil }
	srv := httptest.NewServer(NewWebHandler(hub))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/cmd?op=1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST /cmd without session = %d", resp.StatusCode)
	}
	resp, _ = http.Post(srv.URL+"/cmd?op=9", "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /cmd op=9 = %d", resp.StatusCode)
	}
}

func TestEventsAfterAuth(t *testing.T) {
	hub := NewHub(NewSession(make([]byte, 32)))
	var sent []string
	hub.notify = func(uuid string, _ []byte) error { sent = append(sent, uuid); return nil }
	srv := httptest.NewServer(NewWebHandler(hub))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)

	next := func() string {
		for lines.Scan() {
			if l := lines.Text(); strings.HasPrefix(l, "data: ") {
				return l
			}
		}
		t.Fatal("event stream ended")
		return ""
	}
	if l := next(); !strings.Contains(l, `"linked":false`) {
		t.Fatalf("first event = %s", l)
	}
	hub.OnAuth(make([]byte, 16))
	if l := next(); !strings.Contains(l, `"linked":true`) {
		t.Fatalf("event after AUTH = %s", l)
	}
	if len(sent) != 1 || sent[0] != AuthUUID {
		t.Fatalf("notifications = %v", sent)
	}
	if !hub.Send(OpNext, 0) || len(sent) != 2 || sent[1] != CmdUUID {
		t.Fatalf("Send with session failed: %v", sent)
	}
}
