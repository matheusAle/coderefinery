// Package gate is the gates of docs/design-monorepo.md §11.3 and
// docs/design-cli.md §4.5: what fails a change, judged against its
// baseline.
//
// The finding ratchet (classify.go) compares every gate finding of the
// head with the base's by its line-free key:
//
//   - new: over in the head, absent or under in the base. Fails
//     (gates.findings.new) unless a decision accepts it.
//   - newly judged: a survivor in a function the base has no mutant of
//     (never mutation-tested there), on a line the change did not add or
//     edit; with no baseline findings at all, any finding off the changed
//     lines. Old code judged for the first time: reported
//     (gates.findings.newly-judged warns). On a changed line it is new.
//   - deferred: a new survivor the baseline shows another suite covering:
//     this call cannot know whether that suite kills it, so it is listed
//     and never fails; store merge judges it.
//   - worsened: over in both, the head worse (a higher CRAP, similarity
//     or React metric; a lower mutation score of a function; a test that
//     exists on the base and is now shadowed). Reported; it fails only
//     with gates.findings.worsened=fail.
//   - fixed: over in the base, gone or under in the head. The floor moves.
//   - improved: over in both, the head better. unchanged: the same value.
//
// Renamed files keep their keys (git -M maps base paths onto head paths)
// and a function moved to another file keeps its finding when it is the
// only candidate. Accepted findings never fail and are listed.
package gate
