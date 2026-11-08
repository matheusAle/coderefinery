package mutate

// Ported from upstream tests/test_engine.py and the engine/worker parts of
// tests/test_boundaries.py.

import (
	"runtime"
	"testing"
)

func TestWorkerCountFollowsSitesCoresAndTheCap(t *testing.T) {
	cores := runtime.NumCPU()
	if workerCount(10, 0) != min(10, cores) || workerCount(10, 3) != min(3, cores) || workerCount(2, 8) != min(2, cores) {
		t.Fatal("worker count")
	}
}
