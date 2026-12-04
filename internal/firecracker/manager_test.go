package firecracker

import "testing"

func TestParseVM(t *testing.T) {
	out := "[fc-launcher] log noise\nFC_VM_ID=fc-3fa91c\nFC_GUEST_IP=172.16.0.2\nFC_HOST_IP=172.16.0.1\nFC_TAP=fc0\nFC_DIR=/var/lib/fc-launcher/vms/fc-3fa91c\n"
	vm, err := parseVM(out)
	if err != nil {
		t.Fatal(err)
	}
	if vm.ID != "fc-3fa91c" || vm.GuestIP != "172.16.0.2" || vm.Tap != "fc0" {
		t.Fatalf("unexpected vm: %+v", vm)
	}
	if _, err := parseVM("garbage"); err == nil {
		t.Fatal("expected error for garbage output")
	}
}

func TestShQuote(t *testing.T) {
	if got, want := shQuote("a'b c"), `'a'\''b c'`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestNewVMID(t *testing.T) {
	id, err := NewVMID()
	if err != nil || !idPattern.MatchString(id) {
		t.Fatalf("bad id %q (%v)", id, err)
	}
}
