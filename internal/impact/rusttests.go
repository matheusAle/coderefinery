package impact

// Rust inline test code (testcode.RustTestSpans): a change is a test change
// only when it touches the span of a test-only item, read from the file's
// syntax tree; every other line is source.

import (
	"github.com/coderefinery-dev/coderefinery/internal/change"
	"github.com/coderefinery-dev/coderefinery/internal/testcode"
)

// RustTestChange reports whether a change to the Rust source file p (head
// path) touches its test code: a hunk's head lines inside a test span of
// the head file, or its base lines inside one of the base file (f.OldPath
// at commit; a deleted test is a test change too). An added file is a test
// change when it holds test code.
func RustTestChange(root, commit, p string, f *change.File) bool {
	head := testcode.RustTestSpans(readHead(root, p))
	if f.Whole {
		return len(head) > 0
	}
	var base [][2]int
	if f.OldPath != "" {
		base = testcode.RustTestSpans(showBase(root, commit, f.OldPath))
	}
	for _, h := range f.Hunks {
		if h.NewLines > 0 && overlaps(head, h.NewStart, h.NewStart+h.NewLines-1) ||
			h.OldLines > 0 && overlaps(base, h.OldStart, h.OldStart+h.OldLines-1) {
			return true
		}
	}
	return false
}

// overlaps reports whether lines lo..hi meet one of the spans.
func overlaps(spans [][2]int, lo, hi int) bool {
	for _, s := range spans {
		if s[0] <= hi && s[1] >= lo {
			return true
		}
	}
	return false
}
