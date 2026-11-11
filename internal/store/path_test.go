package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A store restored from a CI cache lives anywhere (--store); the text files
// it indexes stay the project's.
func TestOpenAtAPathOutsideTheRoot(t *testing.T) {
	ctx := context.Background()
	root, cache := t.TempDir(), t.TempDir()
	path := filepath.Join(cache, "nested", "main.db")
	s, err := Open(ctx, root, Options{Tool: "vtest", Now: func() time.Time { return t0 }, Path: path})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	must(t, s.AppendHistory(ctx, HistoryLine{Event: "measure", Commit: "c1", Tree: "tree1", Totals: map[string]float64{}}))
	writeFixture(t, s)
	eq(t, "the store is at the path", []string{s.Path(), s.Root()}, []string{path, root})
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no store at %s: %v", path, err)
	}
	if _, err := os.Stat(DBPath(root)); !os.IsNotExist(err) {
		t.Fatalf("a store at the default path too: %v", err)
	}
	if _, err := os.Stat(filepath.Join(Dir(root), HistoryDir, "2026-11.jsonl")); err != nil {
		t.Fatalf("history is not the project's: %v", err)
	}
	must(t, s.Close())

	again, err := Open(ctx, root, Options{Tool: "vtest", Path: path})
	must(t, err)
	t.Cleanup(func() { again.Close() })
	snaps, err := again.Snapshots(ctx)
	must(t, err)
	eq(t, "reopened: the measured snapshot is there", len(snaps), 1)
}
