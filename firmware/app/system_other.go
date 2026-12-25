//go:build !linux

package main

import (
	"errors"
	"time"
)

// runitSystem only exists on the Car Thing; elsewhere (tests) it refuses.
type runitSystem struct{}

func (runitSystem) Reboot() error   { return errors.New("not supported on this OS") }
func (runitSystem) PowerOff() error { return errors.New("not supported on this OS") }

// setClock is a no-op outside the Car Thing.
func setClock(time.Time) error { return nil }
