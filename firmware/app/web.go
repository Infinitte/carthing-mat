package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
)

//go:embed ui
var uiFiles embed.FS

// Command is a request from the UI, forwarded to HA as JSON once validated.
type Command struct {
	Op     string `json:"op"`
	V      *int   `json:"v,omitempty"`      // volume_set: 0-100
	Offset *int   `json:"offset,omitempty"` // list: page start
	ID     *int   `json:"id,omitempty"`     // play, preset_save: item id from the last list
	N      *int   `json:"n,omitempty"`      // preset_play, preset_save: 1-4
	Dir    *int   `json:"dir,omitempty"`    // player: +1 next, -1 previous
}

var simpleOps = map[string]bool{
	"play_pause": true, "next": true, "previous": true,
	"volume_up": true, "volume_down": true, "shuffle": true,
}

func inRange(v *int, lo, hi int) bool { return v != nil && *v >= lo && *v <= hi }

// Validate checks the command and drops fields that do not belong to its op.
func (c *Command) Validate() error {
	ok := false
	switch {
	case simpleOps[c.Op]:
		c.V, c.Offset, c.ID, c.N, c.Dir = nil, nil, nil, nil, nil
		ok = true
	case c.Op == "player":
		ok = c.Dir != nil && (*c.Dir == 1 || *c.Dir == -1)
		c.V, c.Offset, c.ID, c.N = nil, nil, nil, nil
	case c.Op == "volume_set":
		ok = inRange(c.V, 0, 100)
		c.Offset, c.ID, c.N = nil, nil, nil
		c.Dir = nil
	case c.Op == "list":
		ok = inRange(c.Offset, 0, 100000)
		c.V, c.ID, c.N = nil, nil, nil
		c.Dir = nil
	case c.Op == "play":
		ok = inRange(c.ID, 0, 100000)
		c.V, c.Offset, c.N = nil, nil, nil
		c.Dir = nil
	case c.Op == "preset_play":
		ok = inRange(c.N, 1, 4)
		c.V, c.Offset, c.ID = nil, nil, nil
		c.Dir = nil
	case c.Op == "preset_save":
		// Without an id, HA saves the last playlist started from the Car Thing.
		ok = inRange(c.N, 1, 4) && (c.ID == nil || inRange(c.ID, 0, 100000))
		c.V, c.Offset = nil, nil
		c.Dir = nil
	}
	if !ok {
		return fmt.Errorf("invalid command %q", c.Op)
	}
	return nil
}

// NewWebHandler serves the UI, the state stream (SSE), album art and commands.
func NewWebHandler(hub *Hub, sys System) http.Handler {
	mux := http.NewServeMux()
	ui, _ := fs.Sub(uiFiles, "ui")
	mux.Handle("/", http.FileServer(http.FS(ui)))

	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		ch, cancel := hub.Subscribe()
		defer cancel()
		for {
			select {
			case <-r.Context().Done():
				return
			case view := <-ch:
				data, _ := json.Marshal(view)
				fmt.Fprintf(w, "data: %s\n\n", data)
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("/art", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseUint(r.URL.Query().Get("id"), 10, 32)
		img := hub.Art(uint32(id))
		if img == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(img)
	})

	mux.HandleFunc("/cmd", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		var cmd Command
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&cmd); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if err := cmd.Validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, _ := json.Marshal(cmd)
		if !hub.Send(data) {
			http.Error(w, "no session with Home Assistant", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Actions on the Car Thing itself.
	post := func(path string, action func() error) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				http.Error(w, "use POST", http.StatusMethodNotAllowed)
				return
			}
			if err := action(); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	post("/pair/accept", hub.Accept)
	post("/pair/cancel", func() error { hub.CancelPairing(); return nil })
	post("/pair/forget", hub.Forget)
	post("/system/reboot", sys.Reboot)
	post("/system/poweroff", sys.PowerOff)
	return mux
}
