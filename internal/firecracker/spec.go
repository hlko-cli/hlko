// Package firecracker provisions and destroys microVMs on a remote host.
package firecracker

import (
	"errors"
	"fmt"
)

// Hard bounds independent of the host.
const (
	MinVCPUs   = 1
	MaxVCPUs   = 32 // Firecracker's own maximum
	MinMemMiB  = 128
	MinDiskMiB = 512
)

// Spec is the resource request for a microVM.
type Spec struct {
	VCPUs   int
	MemMiB  int
	DiskMiB int
}

// HostLimits are the host's available resources.
type HostLimits struct {
	CPUs    int
	MemMiB  int // MemAvailable
	DiskMiB int // free space where VM disks are created
}

// Validate checks the spec against the host: every value must be at least the
// minimum and at most what the host has.
func (s Spec) Validate(l HostLimits) error {
	var errs []error
	if maxCPU := min(l.CPUs, MaxVCPUs); s.VCPUs < MinVCPUs || s.VCPUs > maxCPU {
		errs = append(errs, fmt.Errorf("CPU cores must be between %d and %d", MinVCPUs, maxCPU))
	}
	if s.MemMiB < MinMemMiB || s.MemMiB > l.MemMiB {
		errs = append(errs, fmt.Errorf("RAM must be between %d and %d MiB", MinMemMiB, l.MemMiB))
	}
	if s.DiskMiB < MinDiskMiB || s.DiskMiB > l.DiskMiB {
		errs = append(errs, fmt.Errorf("disk must be between %d and %d MiB", MinDiskMiB, l.DiskMiB))
	}
	return errors.Join(errs...)
}
