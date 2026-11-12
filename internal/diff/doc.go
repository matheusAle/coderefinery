// Package diff is `coderefinery diff` (docs/design-cli.md §4.4) until R3
// removes it: the base snapshot located in the store, a bundle, the last
// checkout or a temporary checkout of the merge base, the head measured
// and judged, both compared by the finding ratchet of internal/gate.
//
// The base snapshot is the baseline: there is no baseline file. A gate
// section judged on one side only cannot be compared and makes the exit 4
// (head findings in changed code still count as new when the base lacks
// the section).
package diff
