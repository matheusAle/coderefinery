package report

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Column is one column of a Table.
type Column struct {
	Title string
	Right bool // right-align (numbers)
	// Max caps the column's width in runes; a longer cell keeps its head
	// and tail around "…" (paths and qualified names stay recognisable).
	// 0 = no cap.
	Max int
}

// Table is a text table: a header line and one line per row, columns two
// spaces apart, widths from the widest cell (in runes), no trailing
// spaces. Rows print in the order they were added: callers add them worst
// first (findings.Sort), so ties keep a stable order. Top > 0 prints only
// the first Top rows and then "… N more (--top 0 prints all)".
type Table struct {
	Columns []Column
	Rows    [][]string
	// Notes are lines printed under a row, indented to its second column
	// (Notes[i] belongs to Rows[i]; shorter than Rows when the last rows
	// have none). Note attaches them; whoever drops rows drops their notes.
	Notes [][]string
	Top   int
}

// NewTable is a table with the given column titles (all left-aligned, no
// cap); set Columns[i].Right or .Max to change one.
func NewTable(titles ...string) *Table {
	t := &Table{}
	for _, title := range titles {
		t.Columns = append(t.Columns, Column{Title: title})
	}
	return t
}

// Add appends a row. Missing cells print empty; extra cells are an error
// of the caller and panic, since the table would misalign.
func (t *Table) Add(cells ...string) {
	if len(cells) > len(t.Columns) {
		panic(fmt.Sprintf("report: row of %d cells in a table of %d columns", len(cells), len(t.Columns)))
	}
	row := make([]string, len(t.Columns))
	copy(row, cells)
	t.Rows = append(t.Rows, row)
}

// Note attaches lines to the last row added.
func (t *Table) Note(lines ...string) {
	for len(t.Notes) < len(t.Rows) {
		t.Notes = append(t.Notes, nil)
	}
	t.Notes[len(t.Rows)-1] = append(t.Notes[len(t.Rows)-1], lines...)
}

// NotesOf is the lines under row i.
func (t *Table) NotesOf(i int) []string {
	if i < len(t.Notes) {
		return t.Notes[i]
	}
	return nil
}

// Len is the number of rows.
func (t *Table) Len() int { return len(t.Rows) }

// Write prints the table on w. A table with no rows prints nothing.
func (t *Table) Write(w io.Writer) {
	if len(t.Rows) == 0 {
		return
	}
	rows := t.Rows
	more := 0
	if t.Top > 0 && len(rows) > t.Top {
		more = len(rows) - t.Top
		rows = rows[:t.Top]
	}
	cells := make([][]string, 0, len(rows)+1)
	head := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		head[i] = c.Title
	}
	cells = append(cells, head)
	for _, r := range rows {
		line := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			line[i] = Elide(oneLine(r[i]), c.Max)
		}
		cells = append(cells, line)
	}
	widths := make([]int, len(t.Columns))
	for _, line := range cells {
		for i, cell := range line {
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}
	indent := ""
	if len(widths) > 1 {
		indent = strings.Repeat(" ", widths[0]+2)
	}
	var b strings.Builder
	for n, line := range cells {
		b.Reset()
		for i, cell := range line {
			if i > 0 {
				b.WriteString("  ")
			}
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell))
			if t.Columns[i].Right {
				b.WriteString(pad + cell)
			} else {
				b.WriteString(cell + pad)
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
		if n > 0 {
			for _, note := range t.NotesOf(n - 1) {
				fmt.Fprintln(w, indent+oneLine(note))
			}
		}
	}
	if more > 0 {
		fmt.Fprintf(w, "… %d more (--top 0 prints all)\n", more)
	}
}

// oneLine keeps a cell on one line: newlines and tabs become spaces.
func oneLine(s string) string {
	if !strings.ContainsAny(s, "\n\r\t") {
		return s
	}
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
}

// Elide shortens s to at most n runes by replacing its middle with "…"
// (n <= 0, or s short enough: s unchanged).
func Elide(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	r := []rune(s)
	head := (n - 1) / 2
	tail := n - 1 - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

// NA is printed for a value that cannot be computed (CRAP without coverage).
const NA = "N/A"

// Fixed formats v with places decimals; NaN and ±Inf print NA.
func Fixed(v float64, places int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return NA
	}
	return strconv.FormatFloat(v, 'f', places, 64)
}

// Opt formats an optional value (nil prints NA).
func Opt(v *float64, places int) string {
	if v == nil {
		return NA
	}
	return Fixed(*v, places)
}

// Pct formats a ratio in [0,1] as a percentage with one decimal: "87.5%".
func Pct(ratio float64) string {
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return NA
	}
	return strconv.FormatFloat(ratio*100, 'f', 1, 64) + "%"
}

// Loc is "file:line" ("file" when line <= 0, "" when file is empty).
func Loc(file string, line int) string {
	if file == "" || line <= 0 {
		return file
	}
	return file + ":" + strconv.Itoa(line)
}

// ShortHash is the first 12 characters of a tree or commit hash.
func ShortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
