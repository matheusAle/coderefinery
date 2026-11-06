package footprint

// A source map v3 decoder, enough to move an Istanbul location from the
// transformed code (esbuild, swc, ts-jest) back to the original source:
// docs/research/coverage-js.md §4.2. "Greatest lower bound" on the
// generated line reproduces istanbul-lib-source-maps' arm starts.

import (
	"fmt"
	"strings"
)

// sourceMap is a decoded v3 map: per generated line (0-based), its
// segments in column order.
type sourceMap struct {
	lines [][]mapSegment
}

// mapSegment maps a generated column (0-based) to an original line and
// column (0-based).
type mapSegment struct {
	genCol, line, col int
}

const vlqDigits = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// decodeMappings decodes a v3 "mappings" string. Segments without an
// original position (1 field) are skipped.
func decodeMappings(mappings string) (*sourceMap, error) {
	m := &sourceMap{}
	line, col := 0, 0 // the source index (field 2) is not needed: one file per map
	for _, text := range strings.Split(mappings, ";") {
		var segs []mapSegment
		genCol := 0
		for _, seg := range strings.Split(text, ",") {
			if seg == "" {
				continue
			}
			fields, err := vlqFields(seg)
			if err != nil {
				return nil, err
			}
			genCol += fields[0]
			if len(fields) < 4 {
				continue
			}
			line += fields[2]
			col += fields[3]
			segs = append(segs, mapSegment{genCol: genCol, line: line, col: col})
		}
		m.lines = append(m.lines, segs)
	}
	return m, nil
}

// vlqFields decodes one segment's base64 VLQ fields.
func vlqFields(seg string) ([]int, error) {
	var out []int
	shift, value := 0, 0
	for i := 0; i < len(seg); i++ {
		digit := strings.IndexByte(vlqDigits, seg[i])
		if digit < 0 {
			return nil, fmt.Errorf("source map: bad VLQ digit %q", seg[i])
		}
		value |= (digit & 31) << shift
		if digit&32 != 0 {
			shift += 5
			continue
		}
		if value&1 != 0 {
			out = append(out, -(value >> 1))
		} else {
			out = append(out, value>>1)
		}
		shift, value = 0, 0
	}
	if shift != 0 {
		return nil, fmt.Errorf("source map: truncated VLQ segment %q", seg)
	}
	return out, nil
}

// original maps a generated position (1-based line, 0-based column) to the
// original one: the last segment of the line at or before the column, else
// its first segment. ok is false when the line has no mapping.
func (m *sourceMap) original(line, col int) (int, int, bool) {
	if line < 1 || line > len(m.lines) || len(m.lines[line-1]) == 0 {
		return 0, 0, false
	}
	segs := m.lines[line-1]
	best := segs[0]
	for _, s := range segs {
		if s.genCol > col {
			break
		}
		best = s
	}
	return best.line + 1, best.col, true
}
