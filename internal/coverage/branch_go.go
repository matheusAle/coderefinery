package coverage

import (
	"fmt"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/pyfmt"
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
