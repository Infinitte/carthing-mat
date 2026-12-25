// carthing-ma: BLE peripheral for Home Assistant and server for the local UI
// that Chromium shows on the Car Thing.
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
)

func main() {
	keyPath := flag.String("key", "/var/local/carthing-ma/key", "where the pairing key is stored (data partition)")
	listen := flag.String("listen", "127.0.0.1:80", "web UI address")
	adapter := flag.String("adapter", "hci0", "Bluetooth adapter")
	name := flag.String("name", "CarThing", "advertised BLE name")
	versionFile := flag.String("version-file", "/etc/carthing-ma/version.txt", "firmware version")
	flag.Parse()

	version := "unknown"
	if raw, err := os.ReadFile(*versionFile); err == nil {
		version = strings.TrimSpace(string(raw))
	}
	log.Printf("carthing-ma %s, protocol %d", version, Protocol)

	hub, err := NewHub(*keyPath, version)
	if err != nil {
		log.Fatalf("could not load the pairing key: %v", err)
	}
	if hub.Paired() {
		log.Print("paired: waiting for Home Assistant")
	} else {
		log.Print("not paired: add the Car Thing from Home Assistant")
	}

	p, err := StartPeripheral(*adapter, *name, Handlers{
		OnState:    hub.OnState,
		OnAuth:     hub.OnAuth,
		OnPair:     hub.OnPair,
		PairStatus: hub.PairStatus,
	})
	if err != nil {
		// runit restarts the service; this usually means bluetoothd is not ready yet.
		log.Fatalf("could not start the BLE peripheral: %v", err)
	}
	// Writes that arrive before this are answered with no reply; HA retries.
	hub.SetRadio(p)
	log.Printf("advertising %q on %s; UI at http://%s", *name, *adapter, *listen)
	log.Fatal(http.ListenAndServe(*listen, NewWebHandler(hub, runitSystem{})))
}
