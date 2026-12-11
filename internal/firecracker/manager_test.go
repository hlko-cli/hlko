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

func TestParseList(t *testing.T) {
	out := "fc-aaaaaa 0 1 2 512 2048\nfc-bbbbbb 65 0 1 256 1024\nbogus line\n"
	got := parseList(out, "/var/lib/fc-launcher")
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2", len(got))
	}
	if !got[0].Running || got[0].VM.GuestIP != "172.16.0.2" || got[0].MemMiB != 512 {
		t.Fatalf("unexpected first entry: %+v", got[0])
	}
	// slot 65 -> offset 260 -> 172.16.1.4/30 -> guest .6
	if got[1].Running || got[1].VM.GuestIP != "172.16.1.6" || got[1].VM.Tap != "fc65" {
		t.Fatalf("unexpected second entry: %+v", got[1])
	}
}

func TestParseTemplates(t *testing.T) {
	got := parseTemplates("ubuntu-24.04-noble 1100\ndefault 900\nBad_Name 5\nlegacy-image 1500\nx notanumber\n")
	if len(got) != 3 || got[0].Name != "ubuntu-24.04-noble" || got[0].MinDiskMiB != 1100 || got[2].Name != "legacy-image" {
		t.Fatalf("unexpected templates: %+v", got)
	}
}
