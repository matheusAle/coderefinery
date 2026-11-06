package coverage

import (
	"fmt"
	"strings"

	"github.com/matheusAle/coderefinery/internal/pyfmt"
)

// GoBlock is one line of a Go coverprofile: a block of File (an import-path
// key) from Start to End (line, column), its statement count and hits.
type GoBlock struct {
	File        string
	Pos         [4]int // start line, start column, end line, end column
	Stmts, Hits int
}

// ParseGoBlockLine reads one coverprofile line. ok is false for the mode
// header and blank lines; err names a malformed line (n is its 1-based
// number).
func ParseGoBlockLine(raw string, n int) (b GoBlock, ok bool, err error) {
	line := PyStrip(raw)
	if line == "" || strings.HasPrefix(line, "mode:") {
		return b, false, nil
	}
	bad := fmt.Errorf("invalid coverage segment on line %d: %s", n, pyfmt.PyRepr(raw))
	fields := strings.FieldsFunc(line, isPySpace)
	if len(fields) != 3 {
		return b, false, bad
	}
	colon := strings.LastIndexByte(fields[0], ':')
	if colon < 0 {
		return b, false, bad
	}
	b.File = fields[0][:colon]
	if _, err := fmt.Sscanf(fields[0][colon+1:]+" "+fields[1]+" "+fields[2], "%d.%d,%d.%d %d %d",
		&b.Pos[0], &b.Pos[1], &b.Pos[2], &b.Pos[3], &b.Stmts, &b.Hits); err != nil {
		return b, false, bad
	}
	return b, true, nil
}

// ParseGoBlocks reads a Go coverprofile keeping block columns. Go's cover
// tool counts basic blocks: an `if` body is a block, its condition is not.
// Granularity: block (never called a branch). Repeated blocks (one per test
// binary) add up.
func ParseGoBlocks(text string) (*BranchSet, error) {
	set := &BranchSet{}
	index := map[string]map[[4]int]int{}
	for i, raw := range SplitLines(text) {
		b, ok, err := ParseGoBlockLine(raw, i+1)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if index[b.File] == nil {
			index[b.File] = map[[4]int]int{}
			set.add(b.File, &BranchFile{Language: "go", Granularity: GranBlock})
		}
		f := set.Files[b.File]
		if at, ok := index[b.File][b.Pos]; ok {
			f.Arms[at].Hits += b.Hits
			continue
		}
		index[b.File][b.Pos] = len(f.Arms)
		f.Arms = append(f.Arms, ArmHit{Line: b.Pos[0], Column: b.Pos[1], EndLine: b.Pos[2], EndColumn: b.Pos[3],
			Kind: KindBlock, Hits: b.Hits, Reached: -1})
	}
	return set, nil
}
