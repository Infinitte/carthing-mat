// carthing-ma: BLE peripheral for Home Assistant and server for the local UI
// that Chromium shows on the Car Thing.
package main

import (
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"sync/atomic"
)

func main() {
	keyPath := flag.String("key", "/etc/carthing-ma/key", "file with the shared key (64 hex)")
	listen := flag.String("listen", "127.0.0.1:80", "web UI address")
	adapter := flag.String("adapter", "hci0", "Bluetooth adapter")
	name := flag.String("name", "CarThing", "advertised BLE name")
	flag.Parse()

	raw, err := os.ReadFile(*keyPath)
	if err != nil {
		log.Fatalf("could not read the key: %v", err)
	}
	key, err := ParseKey(string(raw))
	if err != nil {
		log.Fatal(err)
	}

	hub := NewHub(NewSession(key))
	var periph atomic.Pointer[Peripheral]
	// HA can write to AUTH as soon as the service is registered, before
	// StartPeripheral returns: until then the write is dropped and HA retries.
	hub.notify = func(uuid string, data []byte) error {
		p := periph.Load()
		if p == nil {
			return errors.New("peripheral not ready yet")
		}
		return p.Notify(uuid, data)
	}
	p, err := StartPeripheral(*adapter, *name, hub.OnState, hub.OnAuth)
	if err != nil {
		// runit restarts the service; this usually means bluetoothd is not ready yet.
		log.Fatalf("could not start the BLE peripheral: %v", err)
	}
	periph.Store(p)
	log.Printf("advertising %q on %s; UI at http://%s", *name, *adapter, *listen)
	log.Fatal(http.ListenAndServe(*listen, NewWebHandler(hub)))
}
