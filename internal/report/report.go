// Package report is the shared presentation layer of the new surface
// (docs/design-cli.md §2.5, §2.7): the one machine format (Doc, the --json
// envelope), the text tables every command prints on stdout (Table,
// Section, Write), the "not judged" model (NotJudged: which measure layer
// a section lacked, and the measure command that would supply it) and the
// exit-code table with its mapping (Exit).
//
// assay, refine, measure --gate and export render through it, so every command
// prints the same table shape, the same not-judged lines and the same JSON
// envelope, and exits by the same rules. It never reads the store; callers
// pass findings and not-judged sections in.
package report

import (
	"encoding/json"
	"io"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Exit codes (§2.7), the same for every command.
const (
	ExitOK        = 0 // ok; no unaccepted finding at or over a threshold
	ExitError     = 1 // usage, config, git or internal error
	ExitCannot    = 2 // cannot measure: a test or build failed, no results, a tool missing
	ExitGate      = 3 // gate failed: an unaccepted finding at/over threshold (measure --gate: a regression)
	ExitNotJudged = 4 // a layer listed in gates.require is missing or stale
)

// Exit maps what a command judged onto its exit code. reportOnly
// (--report-only) always exits 0. Otherwise a finding that gates
// (findings.Finding.Gates) and is not accepted is ExitGate; else a
// not-judged section whose missing layers include one of require
// (config gates.require) is ExitNotJudged; else ExitOK. A failed gate wins
// over a missing layer: judging more could only add findings.
func Exit(fs []findings.Finding, notJudged []NotJudged, require []string, reportOnly bool) int {
	if reportOnly {
		return ExitOK
	}
	for _, f := range fs {
		if f.Gates() && f.Status != findings.Accepted {
			return ExitGate
		}
	}
	if len(Required(notJudged, require)) > 0 {
		return ExitNotJudged
	}
	return ExitOK
}

// Schema is the version of every --json document.
const Schema = 1

// Snapshot identifies the snapshot a document describes. ID is 0 (and
// left out) when there is none yet (measure --plan).
type Snapshot struct {
	ID       int64  `json:"id,omitempty"`
	Commit   string `json:"commit"` // "" outside git
	Tree     string `json:"tree"`
	Dirty    bool   `json:"dirty"`
	Tool     string `json:"tool,omitempty"`    // coderefinery version that created it
	Created  string `json:"created,omitempty"` // RFC 3339 UTC
	Complete bool   `json:"complete"`          // measure finished
}

// SnapshotOf is the document form of a stored snapshot.
func SnapshotOf(s store.Snapshot) *Snapshot {
	created := ""
	if !s.Created.IsZero() {
		created = s.Created.UTC().Format("2006-01-02T15:04:05Z")
	}
	return &Snapshot{ID: s.ID, Commit: s.Commit, Tree: s.Tree, Dirty: s.Dirty, Tool: s.Tool, Created: created, Complete: s.Complete}
}

// Doc is the one machine format (§2.7): what every command prints with
// --json, one document on stdout.
//
//	{"schema": 1, "command": "assay", "snapshot": {...} | null,
//	 "sections": {"<section>": <command-specific>, ...},
//	 "findings": [findings.Finding, ...],   // worst first, never truncated
//	 "not_judged": [NotJudged, ...]}
//
// Findings are the gate's input and live only in "findings"; a section
// holds what is not a finding (counts, thresholds, rows under threshold).
type Doc struct {
	Schema    int                `json:"schema"`
	Command   string             `json:"command"`
	Snapshot  *Snapshot          `json:"snapshot"`
	Sections  map[string]any     `json:"sections"`
	Findings  []findings.Finding `json:"findings"`
	NotJudged []NotJudged        `json:"not_judged"`
}

// NewDoc is an empty document of command (sections, findings and
// not_judged encode as {} and [] until filled).
func NewDoc(command string, snap *Snapshot) *Doc {
	return &Doc{Schema: Schema, Command: command, Snapshot: snap, Sections: map[string]any{}}
}

// Write encodes d on w: indented two spaces, one trailing newline, nil
// lists as [] and a nil section map as {}, findings worst first
// (findings.Sort) and not-judged sections by layer and section, so the
// same data always prints the same bytes.
func (d *Doc) Write(w io.Writer) error {
	out := *d
	out.Schema = Schema
	if out.Sections == nil {
		out.Sections = map[string]any{}
	}
	out.Findings = append([]findings.Finding{}, d.Findings...)
	findings.Sort(out.Findings)
	out.NotJudged = append([]NotJudged{}, d.NotJudged...)
	SortNotJudged(out.NotJudged)
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}
