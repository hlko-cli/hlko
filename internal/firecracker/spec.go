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
	VCPUs    int
	MemMiB   int
	DiskMiB  int
	Template string // OS template name, see Manager.Templates
}

// HostLimits are the host's available resources.
type HostLimits struct {
	CPUs    int
	MemMiB  int // MemAvailable
	DiskMiB int // free space where VM disks are created

	// MinDiskMiB is the smallest disk the base root filesystem fits on (0 = unknown).
	// Any size from here up works: each VM's disk is built at the size requested.
	MinDiskMiB int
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
	if minDisk := max(MinDiskMiB, l.MinDiskMiB); s.DiskMiB < minDisk || s.DiskMiB > l.DiskMiB {
		errs = append(errs, fmt.Errorf("disk must be between %d and %d MiB", minDisk, l.DiskMiB))
	}
	return errors.Join(errs...)
}
