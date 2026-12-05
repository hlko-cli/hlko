package tui

import (
	"golang.org/x/crypto/ssh"

	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/keygen"
	"github.com/saumyadip/fc-launcher/internal/sshx"
)

type connectedMsg struct {
	client *sshx.Client
	mgr    *firecracker.Manager
	limits firecracker.HostLimits
	vms    []*vmEntry // microVMs already present on the host
}

type connectFailedMsg struct{ err error }

type limitsMsg struct {
	limits firecracker.HostLimits
	err    error
}

// Messages below are tagged with the VM id so several VMs can be worked on
// concurrently.

type keysReadyMsg struct {
	id   string
	keys *keygen.KeyPair
}

type provisionedMsg struct {
	id string
	vm *firecracker.VM
}

type guestReadyMsg struct {
	id    string
	guest *ssh.Client
	open  bool // open a shell as soon as connected
}

type guestFailedMsg struct {
	id  string
	err error
}

type stepFailedMsg struct {
	id  string
	err error
}

type sessionEndedMsg struct {
	id  string
	err error
}

type destroyedMsg struct {
	id  string
	err error
}
