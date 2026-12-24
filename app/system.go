package main

// System restarts or powers off the Car Thing.
type System interface {
	Reboot() error
	PowerOff() error
}
