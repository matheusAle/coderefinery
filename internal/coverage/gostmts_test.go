package coverage

import (
	"reflect"
	"testing"
)

// goCoverSample exercises every cut cmd/cover makes: if / else-if / else,
// a switch with an empty default, a function literal, a labeled for and a
// label that is a goto target.
const goCoverSample = `package sample

func Grade(n int) string {
	x := n * 2
	if x > 10 {
		return "a"
	} else if x > 5 {
		return "b"
	} else {
		x++
	}
	switch {
	case x == 1:
		x++
		x--
	default:
	}
	f := func() int { a := 1; return a }
	_ = f
loop:
	for i := 0; i < 3; i++ {
		if i == 2 {
			break loop
		}
	}
	x = 3
	goto done
done:
	x++
	return "c"
}
`

func TestGoBlockStatementsMatchesGoCoverProfile(t *testing.T) {
	got, err := GoBlockStatements([]byte(goCoverSample))
	if err != nil {
		t.Fatal(err)
	}
	// The blocks and statement counts `go test -coverprofile` printed for
	// this file (go1.26, mode set), less 16.10-16.10: the empty default, 0 statements.
	want := map[string]int{
		"3.26-5.12": 2, "5.12-7.3": 1, "7.8-7.18": 1, "7.18-9.3": 1, "9.8-11.3": 1, "12.2-12.9": 1,
		"13.14-15.6": 2, "18.2-18.18": 1, "18.18-18.38": 2, "19.2-21.25": 2, "21.25-22.13": 1,
		"22.13-23.14": 1, "26.2-27.11": 2, "29.2-30.12": 2,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blocks:\n got %v\nwant %v", got, want)
	}
}

func TestGoBlockStatementsRejectsSourceThatDoesNotParse(t *testing.T) {
	if _, err := GoBlockStatements([]byte("package x\nfunc {")); err == nil {
		t.Fatal("want a parse error")
	}
}

// A block's executable lines are the first lines of the statements it
// counts: none of the blank or comment lines between them, nor a closing
// brace, though the block spans them.
func TestGoBlockLinesAreTheLinesItsStatementsStartOn(t *testing.T) {
	got, err := GoBlockLines([]byte(goCoverSample))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]int{
		"3.26-5.12": {4, 5}, "5.12-7.3": {6}, "7.8-7.18": {7}, "7.18-9.3": {8}, "9.8-11.3": {10}, "12.2-12.9": {12},
		"13.14-15.6": {14, 15}, "18.2-18.18": {18}, "18.18-18.38": {18, 18}, "19.2-21.25": {19, 20, 21}, "21.25-22.13": {22},
		"22.13-23.14": {23}, "26.2-27.11": {26, 27}, "29.2-30.12": {29, 30},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lines:\n got %v\nwant %v", got, want)
	}
	// smoke: a line per statement, and the labeled for's header line besides
	counts, _ := GoBlockStatements([]byte(goCoverSample))
	for id, lines := range got {
		if extra := map[bool]int{true: 1}[id == "19.2-21.25"]; len(lines) != counts[id]+extra {
			t.Errorf("block %s has %d statements, %d lines", id, counts[id], len(lines))
		}
	}
}
