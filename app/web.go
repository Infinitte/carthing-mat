package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
)

//go:embed ui
var uiFiles embed.FS

// NewWebHandler serves the UI, the state stream (SSE) and the commands.
func NewWebHandler(hub *Hub) http.Handler {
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

	mux.HandleFunc("/cmd", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		op, err := strconv.Atoi(r.URL.Query().Get("op"))
		if err != nil || op < OpPlayPause || op > OpVolumeSet {
			http.Error(w, "invalid op", http.StatusBadRequest)
			return
		}
		arg, _ := strconv.Atoi(r.URL.Query().Get("arg"))
		if arg < 0 || arg > 100 {
			http.Error(w, "invalid arg", http.StatusBadRequest)
			return
		}
		if !hub.Send(byte(op), byte(arg)) {
			http.Error(w, "no session with Home Assistant", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Pairing actions from the Car Thing's own screen and knob.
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
	return mux
}
