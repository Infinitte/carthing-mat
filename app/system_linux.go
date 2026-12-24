package main

import (
	"log"
	"os/exec"
	"syscall"
	"time"
)

// runitSystem asks runit for an orderly shutdown (Void's reboot/poweroff), and
// falls back to the reboot syscall if that does not work.
type runitSystem struct{}

func (runitSystem) Reboot() error   { return shutdown("reboot", syscall.LINUX_REBOOT_CMD_RESTART) }
func (runitSystem) PowerOff() error { return shutdown("poweroff", syscall.LINUX_REBOOT_CMD_POWER_OFF) }

// setClock sets the system clock when it is more than 2 s off.
func setClock(t time.Time) error {
	if d := time.Since(t); d < 2*time.Second && d > -2*time.Second {
		return nil
	}
	tv := syscall.NsecToTimeval(t.UnixNano())
	return syscall.Settimeofday(&tv)
}

func shutdown(command string, fallback int) error {
	// Answer the HTTP request first; the shutdown kills Chromium and us.
	go func() {
		time.Sleep(300 * time.Millisecond)
		log.Printf("running %s", command)
		err := exec.Command(command).Run()
		if err == nil {
			return
		}
		log.Printf("%s failed (%v), using the reboot syscall", command, err)
		syscall.Sync()
		if err := syscall.Reboot(fallback); err != nil {
			log.Printf("reboot syscall failed: %v", err)
		}
	}()
	return nil
}
