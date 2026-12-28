package tui

import (
	"golang.org/x/crypto/ssh"

	"github.com/saumyadip/hlko/internal/firecracker"
	"github.com/saumyadip/hlko/internal/keygen"
	"github.com/saumyadip/hlko/internal/servers"
	"github.com/saumyadip/hlko/internal/sshx"
	"github.com/saumyadip/hlko/internal/storage"
)

// ---- accounts and storage ----

type accountServersMsg struct {
	list []storage.AccountServer
	err  error
}

type accountServerSavedMsg struct {
	err    error
	notice string
}

// loginPasswordDoneMsg: username and password were accepted; the server now wants the authenticator code.
type loginPasswordDoneMsg struct{ err error }

// localResetMsg: the forgotten-master-password reset finished.
type localResetMsg struct{ err error }

type localVaultMsg struct {
	exists bool
	err    error
}

// unlockedMsg reports that the vault is open (after the code and vault for an
// account, or the master password for local mode) and carries the saved servers.
type unlockedMsg struct {
	key     []byte
	svc     *servers.Service
	records []servers.Record
	stage   string // "otp" or "vault": where to return on error
	err     error
}

type recordsMsg struct {
	records []servers.Record
	notice  string
	err     error
}

type passwordChangedMsg struct{ err error }

type logoutDoneMsg struct{}

// ---- ssh connection ----

type sshConnectedMsg struct {
	client  *sshx.Client
	srv     servers.Server
	updated *servers.Record // set when a fingerprint was just trusted
}

type sshFailedMsg struct{ err error }

type hostKeyMsg struct {
	err *sshx.HostKeyError
	srv servers.Server
}

// ---- firecracker ----

type fcReadyMsg struct {
	limits    firecracker.HostLimits
	status    firecracker.Status
	templates []firecracker.Template
	vms       []*vmEntry
}

type fcSudoMsg struct{ err error } // sudo needs a (different) password

type fcFailedMsg struct{ err error }

type fcRefreshMsg struct {
	limits    firecracker.HostLimits
	status    firecracker.Status
	templates []firecracker.Template
	err       error
	openForm  bool
}

type installDoneMsg struct{ err error }

type controlDoneMsg struct {
	id     string
	action string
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
	id  string // "" for the host's own shell
	err error
}

type destroyedMsg struct {
	id  string
	err error
}
