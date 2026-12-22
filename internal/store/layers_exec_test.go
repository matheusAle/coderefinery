package store

import (
	"context"
	"testing"
)

// A file version has one set of executable lines: the tools' rows OR'ed,
// the parser's only when no tool reported the version, never both.
func TestExecOfNeverOrsAToolsLinesWithTheParsers(t *testing.T) {
	tool1 := FileCoverage{FileVersion: 3, Exec: BitsOf(5, 6)}
	tool2 := FileCoverage{FileVersion: 3, Exec: BitsOf(6, 9)}
	parsed := FileCoverage{FileVersion: 3, Exec: BitsOf(1, 5, 6, 7), Parsed: true}
	eq(t, "tools and the parser", ExecOf([]FileCoverage{parsed, tool1, tool2}).Ints(), []int{5, 6, 9})
	eq(t, "the parser alone", ExecOf([]FileCoverage{parsed, {FileVersion: 3, Exec: BitsOf(8), Parsed: true}}).Ints(), []int{1, 5, 6, 7, 8})
	eq(t, "no row", ExecOf(nil).Ints(), []int(nil))

	te := ToolExec{}
	for _, c := range []FileCoverage{parsed, tool1, tool2, {FileVersion: 4, Exec: BitsOf(2), Parsed: true}} {
		te.Add(c)
	}
	eq(t, "a parser row takes its version's tool lines", te.Exec(parsed).Ints(), []int{5, 6, 9})
	eq(t, "a tool row keeps its own", te.Exec(tool1).Ints(), []int{5, 6})
	other := FileCoverage{FileVersion: 4, Exec: BitsOf(2), Parsed: true}
	eq(t, "a version no tool reported keeps the parser's", te.Exec(other).Ints(), []int{2})
	eq(t, "smoke: only tool versions are in it", len(te), 1)
}

func TestToolExecOfReadsTheToolRowsOfTheRuns(t *testing.T) {
	ctx := context.Background()
	s := openTest(t, "")
	fx := writeFixture(t, s)
	te, err := s.ToolExecOf(ctx, []int64{fx.cover})
	must(t, err)
	eq(t, "calc.py's tool lines, util.py (the parser's) left out", te, ToolExec{fx.fvCalc: BitsOf(1, 2, 3, 4, 6, 12, 14)})
	none, err := s.ToolExecOf(ctx, nil)
	must(t, err)
	eq(t, "smoke: no run, nothing", len(none), 0)
}
