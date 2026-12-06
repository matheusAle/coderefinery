package mutate

import "syscall"

// getsid is getsid(2): the session id of pid. Linux's syscall package has
// no Getsid (golang.org/x/sys/unix has, but this module stays stdlib-only
// beside the SQLite driver), so it is the raw system call here.
func getsid(pid int) (int, error) {
	sid, _, errno := syscall.RawSyscall(syscall.SYS_GETSID, uintptr(pid), 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(sid), nil
}
