package main

import (
	"encoding/json"
	"log"
	"sync"
)

// PlayerState is what HA sends in STATE.
type PlayerState struct {
	State  string  `json:"s"`
	Title  string  `json:"t"`
	Artist string  `json:"a"`
	Volume float64 `json:"v"`
}

// View is what the web UI receives.
type View struct {
	Linked bool        `json:"linked"`
	Player PlayerState `json:"player"`
}

// Hub serializes access to the session and fans the state out to the UI.
type Hub struct {
	mu      sync.Mutex
	session *Session
	view    View
	notify  func(uuid string, data []byte) error
	subs    map[chan View]struct{}
}

func NewHub(session *Session) *Hub {
	return &Hub{session: session, subs: map[chan View]struct{}{}}
}

func (h *Hub) OnAuth(nonceH []byte) {
	h.mu.Lock()
	reply, err := h.session.Auth(nonceH)
	h.mu.Unlock()
	if err != nil {
		log.Printf("AUTH dropped: %v", err)
		return
	}
	if err := h.notify(AuthUUID, reply); err != nil {
		log.Printf("could not answer AUTH: %v", err)
		return
	}
	log.Print("new session with Home Assistant")
	h.update(func(v *View) { v.Linked = true })
}

func (h *Hub) OnState(chunk []byte) {
	h.mu.Lock()
	data, err := h.session.StateChunk(chunk)
	h.mu.Unlock()
	if err != nil {
		log.Printf("STATE dropped: %v", err)
		return
	}
	if data == nil {
		return
	}
	var st PlayerState
	if err := json.Unmarshal(data, &st); err != nil {
		log.Printf("STATE unreadable: %v", err)
		return
	}
	h.update(func(v *View) { v.Player = st })
}

// Send sends a command to HA. It returns false if there is no session yet.
func (h *Hub) Send(op, arg byte) bool {
	h.mu.Lock()
	packet, err := h.session.Command(op, arg)
	h.mu.Unlock()
	if err != nil {
		log.Printf("command %d not sent: %v", op, err)
		return false
	}
	if err := h.notify(CmdUUID, packet); err != nil {
		log.Printf("command %d not sent: %v", op, err)
		return false
	}
	return true
}

func (h *Hub) update(change func(*View)) {
	h.mu.Lock()
	change(&h.view)
	view := h.view
	for ch := range h.subs {
		select {
		case ch <- view:
		default: // slow client: it gets the next change
		}
	}
	h.mu.Unlock()
}

// Subscribe returns a channel with the current view and every later change.
func (h *Hub) Subscribe() (chan View, func()) {
	ch := make(chan View, 4)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	ch <- h.view
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}
