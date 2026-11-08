package react

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RenderStats are one component's renders in the profiled test run.
type RenderStats struct {
	Renders int     // commits in which the component rendered
	Mounts  int     // of those, first renders of a new instance
	TotalMs float64 // sum of React's actualDuration over the renders
	MaxMs   float64 // the largest actualDuration
}

// Updates are the renders of instances already mounted (re-renders).
func (s RenderStats) Updates() int { return s.Renders - s.Mounts }

// Profile is the merged profiler output of one `measure --renders` run.
type Profile struct {
	Runners    []string               // the test runners used, in package order
	Components map[string]RenderStats // by runtime component name
	Renderers  int                    // react-dom injections seen (0: React never connected)
	Untimed    bool                   // a render had no actualDuration (production build)
	Error      string                 // the profiler hook threw
}

// profileFile is what the generated hook writes (profile_hook.js).
type profileFile struct {
	Renderers  []json.RawMessage `json:"renderers"`
	Components map[string]struct {
		Renders int     `json:"renders"`
		Mounts  int     `json:"mounts"`
		TotalMs float64 `json:"totalMs"`
		MaxMs   float64 `json:"maxMs"`
	} `json:"components"`
	Untimed bool   `json:"untimed"`
	Error   string `json:"error"`
}

// Merge adds one profile-*.json document: counts and totals are summed,
// the maximum is kept.
func (p *Profile) Merge(raw []byte) error {
	var f profileFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	if p.Components == nil {
		p.Components = map[string]RenderStats{}
	}
	p.Renderers += len(f.Renderers)
	p.Untimed = p.Untimed || f.Untimed
	if p.Error == "" {
		p.Error = f.Error
	}
	for name, c := range f.Components {
		s := p.Components[name]
		s.Renders += c.Renders
		s.Mounts += c.Mounts
		s.TotalMs += c.TotalMs
		s.MaxMs = max(s.MaxMs, c.MaxMs)
		p.Components[name] = s
	}
	return nil
}

// ReadProfiles merges every profile-*.json in dir into p.
func (p *Profile) ReadProfiles(dir string) error {
	matches, _ := filepath.Glob(filepath.Join(dir, "profile-*.json"))
	sort.Strings(matches)
	for _, m := range matches {
		raw, err := os.ReadFile(m)
		if err != nil {
			return err
		}
		if err := p.Merge(raw); err != nil {
			return fmt.Errorf("%s: %v", m, err)
		}
	}
	return nil
}

// Problem is the one-line reason the run produced no usable numbers ("" =
// usable).
func (p *Profile) Problem() string {
	switch {
	case p.Error != "":
		return "the render profiler hook failed: " + strings.SplitN(p.Error, "\n", 2)[0]
	case p.Renderers == 0:
		return "React never connected to the render profiler hook (the tests render no React tree, or react-dom was loaded before the setup file)"
	case p.Untimed:
		return "the tests ran a production React build (no render timings); run them with NODE_ENV=test"
	}
	return ""
}

// HotUpdatesPerMount: a component re-renders often when its updates are at
// least this many times its mounts (re-renders per mounted instance).
const HotUpdatesPerMount = 3

// RenderRow is one profiled component joined to its unit.
type RenderRow struct {
	Name      string // the unit's name; the runtime name when ambiguous
	Namespace string // "" when ambiguous
	Path      string
	Ambiguous int // > 1: this many components share the runtime name; not joined
	Stats     RenderStats
	Inline    int  // inline-functions + inline-objects of the unit
	Flagged   bool // re-renders often and passes inline function/object props
}

// UpdatesPerMount is Updates / Mounts (Updates when nothing mounted).
func (r RenderRow) UpdatesPerMount() float64 {
	if r.Stats.Mounts == 0 {
		return float64(r.Stats.Updates())
	}
	return float64(r.Stats.Updates()) / float64(r.Stats.Mounts)
}

// shortName is the runtime name of a unit: TodoList.TodoRow renders as TodoRow.
func shortName(name string) string { return name[strings.LastIndex(name, ".")+1:] }

// esbuildName undoes esbuild's rename of an inner function that shadows
// its binding: `const Label = memo(function Label() {})` runs as Label2.
func esbuildName(name string) string {
	return strings.TrimRight(name, "0123456789")
}

// JoinRenders joins the profile to the component units by name (React
// reports a component's function name or displayName, not its file); a
// name no unit has falls back to its esbuild-renamed form (Label2 -> Label).
// Runtime names that match no unit (library components, test helpers) are
// dropped; a name shared by several units gets one unjoined row. notRendered
// lists the components the tests never rendered, in units order.
func JoinRenders(units []Unit, p Profile) (rows []RenderRow, notRendered []string) {
	byName := map[string][]Unit{}
	for _, u := range units {
		if u.Kind == KindComponent {
			byName[shortName(u.Name)] = append(byName[shortName(u.Name)], u)
		}
	}
	joined := map[string]RenderStats{}
	for name, stats := range p.Components {
		if len(byName[name]) == 0 {
			name = esbuildName(name)
		}
		if len(byName[name]) == 0 {
			continue
		}
		s := joined[name]
		joined[name] = RenderStats{s.Renders + stats.Renders, s.Mounts + stats.Mounts, s.TotalMs + stats.TotalMs,
			max(s.MaxMs, stats.MaxMs)}
	}
	for name, stats := range joined {
		if matches := byName[name]; len(matches) > 1 {
			rows = append(rows, RenderRow{Name: name, Ambiguous: len(matches), Stats: stats})
			continue
		}
		u := byName[name][0]
		row := RenderRow{Name: u.Name, Namespace: u.Namespace, Path: u.Path, Stats: stats,
			Inline: u.Cost.InlineFunctions + u.Cost.InlineObjects}
		row.Flagged = row.Inline > 0 && row.UpdatesPerMount() >= HotUpdatesPerMount
		rows = append(rows, row)
	}
	for _, u := range units {
		if _, ok := joined[shortName(u.Name)]; u.Kind == KindComponent && !ok {
			notRendered = append(notRendered, u.Name)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Stats.Updates() != b.Stats.Updates() {
			return a.Stats.Updates() > b.Stats.Updates()
		}
		if a.Stats.Renders != b.Stats.Renders {
			return a.Stats.Renders > b.Stats.Renders
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Namespace < b.Namespace
	})
	return rows, notRendered
}

// FlagText marks a row that confirms the static render-cost risk.
const FlagText = "re-renders with inline props"
