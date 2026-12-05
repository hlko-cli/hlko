package firecracker

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strconv"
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

// Info is a microVM found on the host by Manager.List.
type Info struct {
	VM      VM
	Running bool
	VCPUs   int
	MemMiB  int
	DiskMiB int
}

// parseList parses the "id idx alive vcpus mem disk" lines printed by the
// listing command and derives each VM's addresses from its network slot.
func parseList(out, baseDir string) []Info {
	var res []Info
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 6 || !idPattern.MatchString(f[0]) {
			continue
		}
		idx, err := strconv.Atoi(f[1])
		if err != nil || idx < 0 {
			continue
		}
		vcpus, _ := strconv.Atoi(f[3])
		mem, _ := strconv.Atoi(f[4])
		disk, _ := strconv.Atoi(f[5])
		off := idx * 4
		res = append(res, Info{
			VM: VM{
				ID:      f[0],
				HostIP:  fmt.Sprintf("172.16.%d.%d", off/256, off%256+1),
				GuestIP: fmt.Sprintf("172.16.%d.%d", off/256, off%256+2),
				Tap:     fmt.Sprintf("fc%d", idx),
				Dir:     path.Join(baseDir, "vms", f[0]),
			},
			Running: f[2] == "1",
			VCPUs:   vcpus,
			MemMiB:  mem,
			DiskMiB: disk,
		})
	}
	return res
}
