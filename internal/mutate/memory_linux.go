package mutate

import (
	"bufio"
	"errors"
	"os"
	"strconv"
	"strings"
)

// physicalMemory is the machine's RAM in bytes: /proc/meminfo's MemTotal
// (memory_other.go elsewhere).
func physicalMemory() (int64, error) {
	m, err := meminfo()
	if err != nil {
		return 0, err
	}
	if m["MemTotal"] <= 0 {
		return 0, errors.New("/proc/meminfo has no MemTotal")
	}
	return m["MemTotal"], nil
}

// systemMemory is the system's free and available memory:
// /proc/meminfo's MemFree and MemAvailable (the kernel's estimate of what
// can be allocated without swapping).
func systemMemory() (sysMemory, error) {
	m, err := meminfo()
	if err != nil {
		return sysMemory{}, err
	}
	avail, ok := m["MemAvailable"]
	if !ok {
		return sysMemory{}, errors.New("/proc/meminfo has no MemAvailable")
	}
	return sysMemory{free: m["MemFree"], available: avail}, nil
}

// meminfo is /proc/meminfo in bytes by key.
func meminfo() (map[string]int64, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]int64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		fields := strings.Fields(rest)
		if !ok || len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		if len(fields) > 1 && fields[1] == "kB" {
			n <<= 10
		}
		out[key] = n
	}
	return out, sc.Err()
}
