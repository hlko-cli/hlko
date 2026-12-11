package tui

import (
	"golang.org/x/crypto/ssh"

	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/keygen"
)

type vmState int

const (
	vmCreating vmState = iota
	vmRunning
	vmStopped
	vmNoKey // exists on the host but this machine has no key for it
	vmFailed
	vmDestroying
	vmStarting
	vmStopping
)

// vmEntry is one microVM in the dashboard.
type vmEntry struct {
	id      string
	spec    firecracker.Spec
	state   vmState
	working bool   // a background reconnect is in progress
	label   string // what the background work is doing
	err     string
	keys    *keygen.KeyPair
	vm      *firecracker.VM
	guest   *ssh.Client // nil until connected through the host
}

func (e *vmEntry) busy() bool {
	return e.working || e.state == vmCreating || e.state == vmDestroying || e.state == vmStarting || e.state == vmStopping
}

func (e *vmEntry) closeGuest() {
	if e.guest != nil {
		_ = e.guest.Close()
		e.guest = nil
	}
}

func (e *vmEntry) stateText() string {
	switch e.state {
	case vmCreating:
		return "creating…"
	case vmRunning:
		return "running"
	case vmStopped:
		return "stopped"
	case vmNoKey:
		return "no local key"
	case vmFailed:
		return "failed"
	case vmDestroying:
		return "destroying…"
	case vmStarting:
		return "starting…"
	case vmStopping:
		return "stopping…"
	}
	return "?"
}

// entryFromInfo adopts a microVM that already exists on the host.
func entryFromInfo(info firecracker.Info, keyDir string) *vmEntry {
	vm := info.VM
	e := &vmEntry{
		id:   vm.ID,
		vm:   &vm,
		spec: firecracker.Spec{VCPUs: info.VCPUs, MemMiB: info.MemMiB, DiskMiB: info.DiskMiB},
	}
	keys, err := keygen.Load(keyDir)
	if err == nil {
		e.keys = keys
	}
	switch {
	case !info.Running:
		e.state = vmStopped
	case err != nil:
		e.state = vmNoKey
	default:
		e.state = vmRunning
	}
	return e
}
