package firecracker

import "testing"

func TestSpecValidate(t *testing.T) {
	limits := HostLimits{CPUs: 4, MemMiB: 2048, DiskMiB: 10000}
	tests := []struct {
		name    string
		spec    Spec
		wantErr bool
	}{
		{"ok", Spec{VCPUs: 2, MemMiB: 512, DiskMiB: 2048}, false},
		{"equal to host", Spec{VCPUs: 4, MemMiB: 2048, DiskMiB: 10000}, false},
		{"too many cpus", Spec{VCPUs: 5, MemMiB: 512, DiskMiB: 2048}, true},
		{"zero cpus", Spec{VCPUs: 0, MemMiB: 512, DiskMiB: 2048}, true},
		{"too much ram", Spec{VCPUs: 1, MemMiB: 4096, DiskMiB: 2048}, true},
		{"too little ram", Spec{VCPUs: 1, MemMiB: 64, DiskMiB: 2048}, true},
		{"too much disk", Spec{VCPUs: 1, MemMiB: 512, DiskMiB: 20000}, true},
		{"too little disk", Spec{VCPUs: 1, MemMiB: 512, DiskMiB: 100}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.spec.Validate(limits); (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSpecValidateImageMinimum(t *testing.T) {
	limits := HostLimits{CPUs: 4, MemMiB: 2048, DiskMiB: 10000, MinDiskMiB: 1200}
	if err := (Spec{VCPUs: 1, MemMiB: 512, DiskMiB: 1000}).Validate(limits); err == nil {
		t.Fatal("disk below the image minimum must be rejected")
	}
	if err := (Spec{VCPUs: 1, MemMiB: 512, DiskMiB: 1200}).Validate(limits); err != nil {
		t.Fatalf("disk equal to the image minimum must be accepted: %v", err)
	}
	if err := (Spec{VCPUs: 1, MemMiB: 512, DiskMiB: 7777}).Validate(limits); err != nil {
		t.Fatalf("any size between min and max must be accepted: %v", err)
	}
}
