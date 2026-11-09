// Package diff is `coderefinery diff` and the ratchet (docs/design-cli.md
// §4.4, docs/product-direction.md §5): the change between the base commit
// (merge-base of HEAD and --base) and the working tree, read from git
// (hunks, a base→head line map, the rename map), and the classification
// of every gate finding of the head snapshot against the base snapshot by
// its line-free key:
//
//   - new: over in the head, absent or under in the base. A regression:
//     the diff fails (exit 3) unless a decision accepts it.
//   - newly judged: a survivor in a function the base has no mutant of
//     (never mutation-tested there), on a line the change did not add or
//     modify. Old code judged for the first time: reported, never fails.
//     On a changed line it is new.
//   - worsened: over in both, the head worse (a higher CRAP, similarity
//     or React metric; a lower mutation score of a function; a test that
//     exists on the base and is now shadowed). Reported; it fails only
//     with ratchet.worsened=fail.
//   - fixed: over in the base, gone or under in the head. The floor moves.
//   - improved: over in both, the head better. unchanged: the same value.
//
// The base snapshot is the baseline: there is no baseline file. Renamed
// files keep their keys (git -M maps base paths onto head paths) and a
// function moved to another file keeps its finding when it is the only
// candidate. Accepted findings never fail and are listed. A gate section
// judged on one side only cannot be compared and makes the exit 4 (head
// findings in changed code still count as new when the base lacks the
// section).
package diff
