//go:build !linux

package mutate

import "syscall"

// getsid is getsid(2): the session id of pid (getsid_linux.go on Linux).
func getsid(pid int) (int, error) { return syscall.Getsid(pid) }
