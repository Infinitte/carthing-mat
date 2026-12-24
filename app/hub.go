package main

import (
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

// PlayerState is what HA sends in STATE.
type PlayerState struct {
	State  string  `json:"s"`
	Title  string  `json:"t"`
	Artist string  `json:"a"`
	Volume float64 `json:"v"`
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
}

// NewHub loads the stored key, if any. A missing key means unpaired.
func NewHub(keyPath string) (*Hub, error) {
	h := &Hub{keyPath: keyPath, pairer: NewPairer(), subs: map[chan View]struct{}{}}
	h.view.Mode = ModeUnpaired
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
	h.view.Linked = true
	h.publishLocked()
}

func (h *Hub) OnState(chunk []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.session == nil {
		return
	}
	data, err := h.session.StateChunk(chunk)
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
	h.view.Player = st
	h.publishLocked()
}

// Send sends a command to HA. It returns false if there is no session yet.
func (h *Hub) Send(op, arg byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.session == nil || h.radio == nil {
		return false
	}
	packet, err := h.session.Command(op, arg)
	if err != nil {
		log.Printf("command %d not sent: %v", op, err)
		return false
	}
	if err := h.radio.Notify(CmdUUID, packet); err != nil {
		log.Printf("command %d not sent: %v", op, err)
		return false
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
