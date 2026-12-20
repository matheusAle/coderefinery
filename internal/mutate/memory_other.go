//go:build !linux

package mutate

import (
	"encoding/binary"
	"fmt"
	"syscall"
)

// physicalMemory is the machine's RAM in bytes: sysctl hw.memsize (macOS;
// memory_linux.go on Linux).
func physicalMemory() (int64, error) {
	n, err := sysctlUint("hw.memsize")
	return int64(n), err
}

// systemMemory is the system's free and available memory (macOS sysctls):
// free is the free pages; available adds the pages the kernel takes back
// without compressing or swapping anything: speculative, purgeable and
// file-backed (vm.page_pageable_external_count) pages. Inactive pages are
// not counted: no sysctl gives them, and macOS's inactive anonymous pages
// are what the compressor takes, the memory that ran out on 2026-12-20.
func systemMemory() (sysMemory, error) {
	var n [5]uint64
	for i, name := range []string{"vm.pagesize", "vm.page_free_count", "vm.page_speculative_count", "vm.page_purgeable_count",
		"vm.page_pageable_external_count"} {
		v, err := sysctlUint(name)
		if err != nil {
			return sysMemory{}, err
		}
		n[i] = v
	}
	page := int64(n[0])
	free := int64(n[1]) * page
	return sysMemory{free: free, available: free + int64(n[2]+n[3]+n[4])*page}, nil
}

// sysctlUint is an unsigned integer sysctl of 4 or 8 bytes (the kernel
// says which; syscall.Sysctl drops a trailing NUL byte, the padding puts it
// back).
func sysctlUint(name string) (uint64, error) {
	raw, err := syscall.Sysctl(name)
	if err != nil {
		return 0, fmt.Errorf("sysctl %s: %v", name, err)
	}
	if len(raw) == 0 || len(raw) > 8 {
		return 0, fmt.Errorf("sysctl %s: %d bytes, not an integer", name, len(raw))
	}
	b := make([]byte, 8)
	copy(b, raw)
	return binary.LittleEndian.Uint64(b), nil
}
