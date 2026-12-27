package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// pairingTimeout drops an attempt whose code nobody confirmed, for example
// when the user closes the dialog in Home Assistant.
const pairingTimeout = 2 * time.Minute

// PlayerState is what HA sends as KindState.
type PlayerState struct {
	State   string    `json:"s"`
	Title   string    `json:"t"`
	Artist  string    `json:"a"`
	Album   string    `json:"al,omitempty"`
	List    string    `json:"pl,omitempty"` // playlist started from the Car Thing
	Shuffle *bool     `json:"sh,omitempty"` // nil when the player cannot shuffle
	Player  string    `json:"pn,omitempty"` // name of the player being controlled
	Index   int       `json:"pi,omitempty"` // its position among the players
	Players int       `json:"pc,omitempty"` // how many players can be controlled
	Volume  float64   `json:"v"`
	ArtID   uint32    `json:"art,omitempty"`   // 0 = no art
	Presets []*string `json:"p,omitempty"`     // names of presets 1-4, null if empty
	Now     int64     `json:"now,omitempty"`   // HA's clock, Unix seconds
	TZ      int       `json:"tz,omitempty"`    // HA's UTC offset, seconds
	Library bool      `json:"lib,omitempty"`   // playlists can be browsed
	Proto   int       `json:"proto,omitempty"` // HA's protocol
	Need    int       `json:"need,omitempty"`  // minimum firmware protocol HA needs
}

// PlayerSummary is one player in an Overview.
type PlayerSummary struct {
	Name   string `json:"n"`
	State  string `json:"s"`
	Title  string `json:"t,omitempty"`
	Artist string `json:"a,omitempty"`
	ArtID  uint32 `json:"art,omitempty"`
}

// Track is the next track of the active player.
type Track struct {
	Title  string `json:"t,omitempty"`
	Artist string `json:"a,omitempty"`
	ArtID  uint32 `json:"art,omitempty"`
}

// Overview is what HA sends as KindPlayers, so the UI can switch player or
// skip a track without waiting for HA.
type Overview struct {
	Players []PlayerSummary `json:"players"`
	Next    *Track          `json:"next,omitempty"`
}

// MediaList is a page of playlists, sent by HA as KindList.
type MediaList struct {
	Kind   string `json:"kind"`
	Offset int    `json:"offset"`
	More   bool   `json:"more"`
	Items  []struct {
		ID   int    `json:"id"`
		Name string `json:"n"`
	} `json:"items"`
}

// Screen modes.
const (
	ModeUnpaired = "unpaired" // waiting for HA to start pairing
	ModeConfirm  = "confirm"  // showing the code, waiting for the user
	ModePaired   = "paired"
)

// View is what the web UI receives.
type View struct {
	Mode     string      `json:"mode"`
	Code     string      `json:"code,omitempty"`
	Accepted bool        `json:"accepted,omitempty"`
	Linked   bool        `json:"linked"`
	Player   PlayerState `json:"player"`
	List     *MediaList  `json:"list,omitempty"`
	Overview *Overview   `json:"overview,omitempty"`
	ListSeq  int         `json:"listSeq,omitempty"` // bumps on every list from HA
	Clock    bool        `json:"clock,omitempty"`   // the system clock was set from HA
	Firmware string      `json:"fw"`                // this firmware's version
	Protocol int         `json:"protocol"`          // this firmware's protocol
}

// Radio is what the hub needs from the BLE side.
type Radio interface {
	Notify(uuid string, data []byte) error
}

// maxChunk is the largest notification we send: 20 bytes fits the minimum
// ATT MTU of 23, whatever adapter or proxy HA connects through.
const maxChunk = 20

// Hub owns the pairing and session state and fans the view out to the UI.
// All protocol state is guarded by mu.
type Hub struct {
	mu      sync.Mutex
	keyPath string
	session *Session // nil while unpaired
	pairer  *Pairer
	pairRx  Reassembler
	view    View
	radio   Radio
	subs    map[chan View]struct{}
	expiry  *time.Timer
	art     *ArtCache
	version string
	hello   bool // hello sent in this session
}

// NewHub loads the stored key, if any. A missing key means unpaired.
func NewHub(keyPath, version string) (*Hub, error) {
	h := &Hub{keyPath: keyPath, version: version, pairer: NewPairer(), subs: map[chan View]struct{}{},
		art: NewArtCache(ArtCacheSize)}
	h.view.Mode = ModeUnpaired
	h.view.Firmware, h.view.Protocol = version, Protocol
	raw, err := os.ReadFile(keyPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		key, err := ParseKey(string(raw))
		if err != nil {
			return nil, err
		}
		h.session = NewSession(key)
		h.view.Mode = ModePaired
	}
	return h, nil
}

// Paired reports whether a key is stored.
func (h *Hub) Paired() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.session != nil
}

// SetRadio connects the hub to the BLE peripheral.
func (h *Hub) SetRadio(r Radio) {
	h.mu.Lock()
	h.radio = r
	h.mu.Unlock()
}

// PairStatus is the byte returned when HA reads PAIR.
func (h *Hub) PairStatus() []byte {
	if h.Paired() {
		return []byte{StatusPaired}
	}
	return []byte{StatusPairable}
}

// --- Pairing ---------------------------------------------------------------

// OnPair handles a chunk written by HA to PAIR.
func (h *Hub) OnPair(chunk []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	msg := h.pairRx.Add(chunk)
	if msg == nil {
		return
	}
	if h.session != nil {
		log.Print("pairing request refused: already paired")
		h.sendPairLocked(errorMsg(errAlreadyPaired))
		return
	}
	reply, key, err := h.pairer.Handle(msg)
	if err != nil {
		log.Printf("pairing message dropped: %v", err)
	}
	if code := h.pairer.Code(); code != "" && h.view.Code != code {
		log.Print("pairing: showing the code, waiting for the user")
		h.view.Mode, h.view.Code, h.view.Accepted = ModeConfirm, code, false
		h.publishLocked()
		h.startExpiryLocked()
	}
	h.sendPairLocked(reply)
	if err != nil {
		// Any failure ends the attempt: HA has to START again and the user
		// gets a new code, so an attacker never gets a second guess.
		h.resetPairingLocked()
		return
	}
	if key != nil {
		h.completeLocked(key)
	}
}

// Accept is the user confirming the code on the Car Thing.
func (h *Hub) Accept() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	reply, key, err := h.pairer.Accept()
	if err != nil {
		return err
	}
	h.view.Accepted = true
	h.publishLocked()
	h.sendPairLocked(reply)
	if key != nil {
		h.completeLocked(key)
	}
	return nil
}

// CancelPairing drops the current attempt; HA has to start again.
func (h *Hub) CancelPairing() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.session == nil {
		h.resetPairingLocked()
	}
}

// Forget deletes the key and goes back to pairing mode.
func (h *Hub) Forget() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := os.Remove(h.keyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	log.Print("pairing forgotten")
	h.session = nil
	h.view.Linked = false
	h.view.Player = PlayerState{}
	h.view.List = nil
	h.view.Overview = nil
	h.art.Clear()
	h.resetPairingLocked()
	return nil
}

func (h *Hub) startExpiryLocked() {
	h.stopExpiryLocked()
	pairer := h.pairer
	h.expiry = time.AfterFunc(pairingTimeout, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.session == nil && h.pairer == pairer {
			log.Print("pairing attempt expired")
			h.resetPairingLocked()
		}
	})
}

func (h *Hub) stopExpiryLocked() {
	if h.expiry != nil {
		h.expiry.Stop()
		h.expiry = nil
	}
}

func (h *Hub) resetPairingLocked() {
	h.stopExpiryLocked()
	h.pairer = NewPairer()
	h.pairRx = Reassembler{}
	h.view.Mode, h.view.Code, h.view.Accepted = ModeUnpaired, "", false
	h.publishLocked()
}

func (h *Hub) completeLocked(key []byte) {
	if err := saveKey(h.keyPath, key); err != nil {
		log.Printf("pairing failed, could not store the key: %v", err)
		h.resetPairingLocked()
		return
	}
	log.Print("paired with Home Assistant")
	h.stopExpiryLocked()
	h.session = NewSession(key)
	h.pairer = NewPairer()
	h.view.Mode, h.view.Code, h.view.Accepted = ModePaired, "", false
	h.publishLocked()
}

func (h *Hub) sendPairLocked(msg []byte) {
	if msg == nil || h.radio == nil {
		return
	}
	for _, chunk := range Frame(msg, maxChunk) {
		if err := h.radio.Notify(PairUUID, chunk); err != nil {
			log.Printf("could not notify PAIR: %v", err)
			return
		}
	}
}

// saveKey writes the key as hex with mode 0600, atomically.
func saveKey(path string, key []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// --- Session ---------------------------------------------------------------

func (h *Hub) OnAuth(nonceH []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.session == nil {
		log.Print("AUTH dropped: not paired")
		return
	}
	reply, err := h.session.Auth(nonceH)
	if err != nil {
		log.Printf("AUTH dropped: %v", err)
		return
	}
	if h.radio == nil {
		return
	}
	if err := h.radio.Notify(AuthUUID, reply); err != nil {
		log.Printf("could not answer AUTH: %v", err)
		return
	}
	log.Print("new session with Home Assistant")
	h.hello = false
	h.view.Linked = true
	h.publishLocked()
}

// OnState handles a chunk written by HA to STATE.
func (h *Hub) OnState(chunk []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.session == nil {
		return
	}
	body, err := h.session.Open(chunk)
	if err != nil {
		log.Printf("message from HA dropped: %v", err)
		return
	}
	if body == nil {
		return
	}
	// The first message HA manages to send proves it is listening: answer
	// with our versions (sending them with AUTH could race HA's setup).
	if !h.hello {
		h.hello = true
		h.sendLocked(h.helloMsg())
	}
	kind, content := body[0], body[1:]
	switch kind {
	case KindState:
		var st PlayerState
		if err := json.Unmarshal(content, &st); err != nil {
			log.Printf("state unreadable: %v", err)
			return
		}
		h.view.Player = st
		if st.Now > 0 {
			// The Car Thing has no RTC and no internet: HA's clock is the reference.
			if err := setClock(time.Unix(st.Now, 0)); err != nil {
				log.Printf("could not set the clock: %v", err)
			} else {
				h.view.Clock = true
			}
		}
	case KindList:
		var list MediaList
		if err := json.Unmarshal(content, &list); err != nil {
			log.Printf("list unreadable: %v", err)
			return
		}
		h.view.List = &list
		h.view.ListSeq++
	case KindArt:
		if len(content) < 4 {
			return
		}
		h.art.Put(binary.BigEndian.Uint32(content), append([]byte(nil), content[4:]...))
		// Nothing on screen changes by itself: the state or overview that
		// uses this id says so.
		return
	case KindPlayers:
		var ov Overview
		if err := json.Unmarshal(content, &ov); err != nil {
			log.Printf("overview unreadable: %v", err)
			return
		}
		h.view.Overview = &ov
	default:
		log.Printf("unknown message kind 0x%02x", kind)
		return
	}
	h.publishLocked()
}

// Art returns a cached album cover, or nil.
func (h *Hub) Art(id uint32) []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.art.Get(id)
}

func (h *Hub) helloMsg() []byte {
	msg, _ := json.Marshal(map[string]any{
		"op": "hello", "fw": h.version, "proto": Protocol, "features": Features, "art_cache": ArtCacheSize,
	})
	return msg
}

// Send sends a JSON command to HA. It returns false if there is no session yet.
func (h *Hub) Send(cmd []byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sendLocked(cmd)
}

func (h *Hub) sendLocked(cmd []byte) bool {
	if h.session == nil || h.radio == nil {
		return false
	}
	msg, err := h.session.Seal(cmd)
	if err != nil {
		log.Printf("command not sent: %v", err)
		return false
	}
	for _, chunk := range Frame(msg, maxChunk) {
		if err := h.radio.Notify(CmdUUID, chunk); err != nil {
			log.Printf("command not sent: %v", err)
			return false
		}
	}
	return true
}

// --- UI fan-out ------------------------------------------------------------

func (h *Hub) publishLocked() {
	view := h.view
	for ch := range h.subs {
		select {
		case ch <- view:
		default: // slow client: it gets the next change
		}
	}
}

// Subscribe returns a channel with the current view and every later change.
func (h *Hub) Subscribe() (chan View, func()) {
	ch := make(chan View, 8)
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
