package coverage

// The lines llvm-cov reports for a file, computed the way llvm-cov does
// (llvm/lib/ProfileData/Coverage/CoverageMapping.cpp): the regions of every
// function record that maps the file become a sorted list of segments
// (SegmentBuilder), and each line is read off the segments that start on it
// and the one wrapping into it (LineCoverageStats). `llvm-cov export
// -format=lcov` writes a DA record for each mapped line. The export's
// file-level segments cannot be used as they are, because ReadLlvmUnits
// leaves out the records of code the run did not execute.

import "sort"

// llvmRegion is one counted region of a file.
type llvmRegion struct {
	start, end [2]int // line, column; end exclusive
	count      int
	kind       int
}

// llvmSegment is where the count of a file changes: llvm's CoverageSegment.
type llvmSegment struct {
	at                      [2]int
	count                   int
	hasCount, entry, gapRgn bool
}

func locLess(a, b [2]int) bool { return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] }

// llvmSegments is SegmentBuilder::buildSegments: the regions sorted
// outermost first, those covering one area combined, then swept.
func llvmSegments(regions []llvmRegion) []llvmSegment {
	rs := append([]llvmRegion(nil), regions...)
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].start != rs[j].start {
			return locLess(rs[i].start, rs[j].start)
		}
		if rs[i].end != rs[j].end {
			return locLess(rs[j].end, rs[i].end) // the enclosing region first
		}
		return rs[i].kind < rs[j].kind
	})
	rs = combineRegions(rs)
	b := &segmentBuilder{}
	b.build(rs)
	return b.segments
}

// combineRegions merges regions covering the same area: counts of the
// same kind as the first one add up.
func combineRegions(rs []llvmRegion) []llvmRegion {
	if len(rs) == 0 {
		return rs
	}
	active := 0
	for i := 1; i < len(rs); i++ {
		if rs[active].start != rs[i].start || rs[active].end != rs[i].end {
			active++
			rs[active] = rs[i]
			continue
		}
		if rs[i].kind == rs[active].kind {
			rs[active].count += rs[i].count
		}
	}
	return rs[:active+1]
}

type segmentBuilder struct {
	segments []llvmSegment
	active   []*llvmRegion
}

// start emits a segment with the count of r at loc; skipped emits one with
// no count.
func (b *segmentBuilder) start(r *llvmRegion, loc [2]int, entry, skipped bool) {
	hasCount := !skipped && r.kind != llvmSkippedRegion
	if n := len(b.segments); n > 0 && !entry && !skipped {
		last := b.segments[n-1]
		if last.hasCount == hasCount && last.count == r.count && !last.entry {
			return // the new segment would not change what the lines show
		}
	}
	s := llvmSegment{at: loc, entry: entry}
	if hasCount {
		s.count, s.hasCount, s.gapRgn = r.count, true, r.kind == llvmGapRegion
	}
	b.segments = append(b.segments, s)
}

// completeUntil emits the segments of the active regions from first on,
// which end before loc (nil: the end of the file), and pops them.
func (b *segmentBuilder) completeUntil(loc *[2]int, first int) {
	done := b.active[first:]
	sort.SliceStable(done, func(i, j int) bool { return locLess(done[i].end, done[j].end) })
	for i := first + 1; i < len(b.active); i++ {
		completed := b.active[i]
		at := b.active[i-1].end
		if loc != nil && at == *loc {
			break
		}
		if at == completed.end {
			continue
		}
		for j := i + 1; j < len(b.active); j++ {
			if completed.end == b.active[j].end {
				completed = b.active[j]
			}
		}
		b.start(completed, at, false, false)
	}
	last := b.active[len(b.active)-1]
	if first > 0 && (loc == nil || last.end != *loc) {
		// the next active region fills the gap up to the new region
		b.start(b.active[first-1], last.end, false, false)
	} else if first == 0 && (loc == nil || *loc != last.end) {
		// no region is active: the gap between functions has no count
		b.start(last, last.end, false, true)
	}
	b.active = b.active[:first]
}

func (b *segmentBuilder) build(rs []llvmRegion) {
	for i := range rs {
		r := &rs[i]
		cur := r.start
		// the active regions that end before this one starts complete
		var keep, done []*llvmRegion
		for _, a := range b.active {
			if locLess(a.end, cur) || a.end == cur {
				done = append(done, a)
			} else {
				keep = append(keep, a)
			}
		}
		if len(done) > 0 {
			b.active = append(keep, done...)
			b.completeUntil(&cur, len(keep))
		}
		gap := r.kind == llvmGapRegion
		if cur == r.end {
			// a zero-length region is never active: the last one is skipped,
			// another takes its predecessor's count
			skipped := i+1 == len(rs) || r.kind == llvmSkippedRegion
			from := r
			if len(b.active) > 0 {
				from = b.active[len(b.active)-1]
			}
			b.start(from, cur, !gap, skipped)
			if skipped && len(b.active) > 0 {
				b.start(b.active[len(b.active)-1], cur, false, false)
			}
			continue
		}
		if i+1 == len(rs) || cur != rs[i+1].start {
			b.start(r, cur, !gap, false)
		}
		b.active = append(b.active, r)
	}
	if len(b.active) > 0 {
		b.completeUntil(nil, 0)
	}
}

// llvmLines is LineCoverageIterator over the segments: each line from the
// first segment's to the last one's that llvm-cov maps, with its count. A
// line is mapped when it does not open with a skipped region and either a
// counted region starts on it or the segment wrapping into it has a count;
// its count is the larger of the wrapped one and those of the regions
// starting on it.
func llvmLines(segs []llvmSegment) map[int]int {
	out := map[int]int{}
	var wrapped *llvmSegment
	i := 0
	for line := 1; i < len(segs); line++ {
		var on []*llvmSegment
		for ; i < len(segs) && segs[i].at[0] == line; i++ {
			on = append(on, &segs[i])
		}
		starts := 0
		entered := false
		for _, s := range on {
			if !s.gapRgn && s.hasCount && s.entry {
				starts++
			}
			entered = entered || s.entry && s.hasCount
		}
		skipped := len(on) > 0 && !on[0].hasCount && on[0].entry
		mapped := !skipped && (wrapped != nil && wrapped.hasCount || starts > 0) || entered
		if mapped {
			count := 0
			if wrapped != nil {
				count = wrapped.count
			}
			for _, s := range on {
				if !s.gapRgn && s.hasCount && s.entry {
					count = max(count, s.count)
				}
			}
			out[line] = count
		}
		if len(on) > 0 {
			wrapped = on[len(on)-1]
		}
	}
	return out
}
