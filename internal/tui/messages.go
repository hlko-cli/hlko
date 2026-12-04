package tui

import (
	"golang.org/x/crypto/ssh"

	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/keygen"
	"github.com/saumyadip/fc-launcher/internal/sshx"
)

// Provisioning step indexes.
const (
	idxKeygen = iota
	idxProvision
	idxConnect
)

type connectedMsg struct {
	client *sshx.Client
	mgr    *firecracker.Manager
	limits firecracker.HostLimits
}

type connectFailedMsg struct{ err error }

type keysReadyMsg struct{ keys *keygen.KeyPair }

type provisionedMsg struct{ vm *firecracker.VM }

type guestReadyMsg struct{ guest *ssh.Client }

type stepFailedMsg struct {
	step int
	err  error
}

type sessionEndedMsg struct{ err error }

type destroyedMsg struct{ err error }
