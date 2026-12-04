package firecracker

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

var idPattern = regexp.MustCompile(`^fc-[a-f0-9]{6}$`)

// VM describes a provisioned microVM.
type VM struct {
	ID      string
	GuestIP string // reachable from the host only
	HostIP  string
	Tap     string
	Dir     string // remote state directory
}

// NewVMID returns an ID like "fc-3fa91c".
func NewVMID() (string, error) {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "fc-" + hex.EncodeToString(b), nil
}

// parseVM reads the FC_KEY=value lines printed by provision.sh.
func parseVM(out string) (*VM, error) {
	kv := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok && strings.HasPrefix(k, "FC_") {
			kv[k] = v
		}
	}
	vm := &VM{
		ID:      kv["FC_VM_ID"],
		GuestIP: kv["FC_GUEST_IP"],
		HostIP:  kv["FC_HOST_IP"],
		Tap:     kv["FC_TAP"],
		Dir:     kv["FC_DIR"],
	}
	if !idPattern.MatchString(vm.ID) || vm.GuestIP == "" {
		return nil, fmt.Errorf("unexpected provisioner output: %q", strings.TrimSpace(out))
	}
	return vm, nil
}
