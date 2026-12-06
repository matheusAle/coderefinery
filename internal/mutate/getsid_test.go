package mutate

import (
	"os"
	"reflect"
	"testing"
)

// getsid reads a process's session: a session leader's and its child's are
// the leader's pid; this test process is in another session.
func TestGetsidReadsTheSessionOfAProcess(t *testing.T) {
	leader, child := spawnSession(t)
	got := make([]int, 0, 3)
	for _, pid := range []int{leader, child, os.Getpid()} {
		sid, err := getsid(pid)
		if err != nil {
			t.Fatalf("getsid(%d): %v", pid, err)
		}
		got = append(got, sid)
	}
	if want := []int{leader, leader}; !reflect.DeepEqual(got[:2], want) {
		t.Errorf("sessions of the leader and its child %v, want %v", got[:2], want)
	}
	if got[2] <= 0 || got[2] == leader {
		t.Errorf("this process's session %d, want a session other than %d", got[2], leader)
	}
}
