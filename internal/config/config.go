// Package config is `.coderefinery/config.json` (docs/design-cli.md §2.8):
// the defaults, the committed file (decoded with DisallowUnknownFields, so a
// typo is an error), `--set key=value` overrides addressing the same dotted
// keys, and validation. Precedence: defaults < file < --set.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Config is every key of §2.8.
type Config struct {
	Thresholds Thresholds `json:"thresholds"`
	Dry        Dry        `json:"dry"`
	JSX        JSX        `json:"jsx"`
	React      React      `json:"react"`
	Refine     Refine     `json:"refine"`
	Mutants    Mutants    `json:"mutants"`
	Measure    Measure    `json:"measure"`
	Impact     Impact     `json:"impact"`
	Paths      Paths      `json:"paths"`
	Gates      Gates      `json:"gates"`
	Store      Store      `json:"store"`
	Work       Work       `json:"work"`
	// Projects are per-project overrides, keyed by the project's dir
	// (relative to the root, "." the root): mutants.engine and mutants.scope.
	Projects map[string]Project `json:"projects"`
}

// Thresholds: CRAP offends at ≥ Crap; a dup or JSX pair at ≥ its score.
type Thresholds struct {
	Crap float64 `json:"crap"`
	Dry  float64 `json:"dry"`
	JSX  float64 `json:"jsx"`
}

// Dry is the dryer candidate size.
type Dry struct {
	MinLines int `json:"min-lines"`
	MinNodes int `json:"min-nodes"`
}

// JSX is the JSX subtree candidate size.
type JSX struct {
	MinElements int `json:"min-elements"`
	MinNodes    int `json:"min-nodes"`
}

// React is the split switch and the per-metric limits of design-react §5:
// a unit offends above a limit; null switches a metric off.
type React struct {
	Split           bool `json:"split"`
	Props           *int `json:"props"`
	BoolProps       *int `json:"bool-props"`
	PassThrough     *int `json:"pass-through"`
	State           *int `json:"state"`
	Effects         *int `json:"effects"`
	Deps            *int `json:"deps"`
	SetterEffects   *int `json:"setter-effects"`
	JSXDepth        *int `json:"jsx-depth"`
	Nested          *int `json:"nested"`
	Elements        *int `json:"elements"`
	InlineFunctions *int `json:"inline-functions"`
	InlineObjects   *int `json:"inline-objects"`
}

// Refine is the test-relevance ratios.
type Refine struct {
	OwnCoverage float64 `json:"own-coverage"`
	OwnScore    float64 `json:"own-score"`
	SamePath    float64 `json:"same-path"`
}

// Mutants is the mutation switches.
type Mutants struct {
	ConfirmSurvivors bool `json:"confirm-survivors"`
	ConfirmKills     bool `json:"confirm-kills"`
	// CanaryRepeats is how many more times the suite runs on unmutated code
	// after the canary, before any mutant (with confirm-kills): a test whose
	// status differs between those runs is flaky and never credited.
	CanaryRepeats int  `json:"canary-repeats"`
	React         bool `json:"react"`
	// Attribution is which suites run a site (design-monorepo §9.2):
	// AttributionComplete (every suite covering it) or
	// AttributionOwnProjectFirst (skip unchanged sites of another project
	// that project's own suites kill in the baseline).
	Attribution string `json:"attribution"`
	// Engine is how mutants run (docs/design-mutants-engine.md):
	// EngineMirrors (a copy of the project per worker, every language) or
	// EngineSchemata (go test, cargo test and cargo nextest calls: every
	// mutant compiled into one build behind a switch, no copy; any other
	// call, or one with coverage instrumentation, still runs on mirrors).
	Engine string `json:"engine"`
	// Scope is which files a call mutates (docs/design-monorepo.md §13.12):
	// ScopeProject (the files under its --project dir; the root project's
	// are the whole repo) or ScopeCovered (also every file of another
	// project its suite's coverage ran). Positionals narrow either, and a
	// positional outside the project brings in the covered files under it.
	Scope string `json:"scope"`
	// MemoryFactor and MinMemoryMB bound a test run's memory: its process
	// tree may hold max(MinMemoryMB, MemoryFactor x the canary's peak) MB,
	// capped by 0.6 x RAM / workers, or the mutant is a <memory> kill
	// (measure --memory-factor and --min-memory-mb beat them).
	MemoryFactor float64 `json:"memory-factor"`
	MinMemoryMB  int     `json:"min-memory-mb"`
	// Limits is how a mutant run narrowed to its covering tests is bounded
	// (internal/mutate limits.go; measure --limits beats it): LimitsPerTest
	// sizes its timeout and memory limit from the stored durations and peaks
	// of the tests it runs; LimitsSuite gives it the whole suite's, as every
	// run had before per-test limits.
	Limits string `json:"limits"`
	// TimeoutOverheadS and MemoryOverheadMB replace the per-run overheads
	// per-test limits measure (null = measured): the seconds a narrowed
	// run's timeout adds to factor x its tests' durations (else 3 x the
	// canary's time beyond its tests), and the MB its memory limit adds to
	// factor x its tests' largest peak (else the canary's peak beyond the
	// largest test's).
	TimeoutOverheadS *float64 `json:"timeout-overhead-s"`
	MemoryOverheadMB *int     `json:"memory-overhead-mb"`
}

// mutants.attribution values.
const (
	AttributionComplete        = "complete"
	AttributionOwnProjectFirst = "own-project-first"
)

// mutants.engine values.
const (
	EngineMirrors  = "mirrors"
	EngineSchemata = "schemata"
)

// mutants.limits values.
const (
	LimitsPerTest = "per-test"
	LimitsSuite   = "suite"
)

// mutants.scope values.
const (
	ScopeProject = "project"
	ScopeCovered = "covered"
)

// Project is one project's overrides (projects.<dir>).
type Project struct {
	Mutants ProjectMutants `json:"mutants"`
}

// ProjectMutants are the mutants keys a project may override; "" = the
// top level's.
type ProjectMutants struct {
	Engine string `json:"engine"`
	Scope  string `json:"scope"`
}

// MutantsEngine is the mutants engine of the project at dir:
// projects.<dir>.mutants.engine, else mutants.engine.
func (c Config) MutantsEngine(dir string) string {
	if e := c.Projects[dir].Mutants.Engine; e != "" {
		return e
	}
	return c.Mutants.Engine
}

// MutantsScope is the mutants scope of the project at dir:
// projects.<dir>.mutants.scope, else mutants.scope.
func (c Config) MutantsScope(dir string) string {
	if s := c.Projects[dir].Mutants.Scope; s != "" {
		return s
	}
	return c.Mutants.Scope
}

// Measure: extra root input files of every suite's input hash.
type Measure struct {
	Inputs []string `json:"inputs"`
}

// Impact is the --affected selection rules (design-monorepo §10).
type Impact struct {
	Ignore    []string `json:"ignore"`
	FullRunOn []string `json:"full-run-on"`
}

// Paths narrow the measured and assayed files.
type Paths struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}

// Store bounds the store and says where it lives.
type Store struct {
	Keep  int `json:"keep"`
	MaxMB int `json:"max-mb"`
	// Path is the store's file, relative to the root unless absolute
	// (design-cli §3.2); --store and $CODEREFINERY_STORE beat it.
	Path string `json:"path"`
}

// DefaultStorePath is store.path's default: <root>/.coderefinery/coderefinery.db.
var DefaultStorePath = filepath.Join(".coderefinery", "coderefinery.db")

// Work bounds .coderefinery/work.
type Work struct {
	MaxMB int `json:"max-mb"`
}

func intp(n int) *int { return &n }

// Default is the configuration with no file and no --set.
func Default() Config {
	return Config{
		Thresholds: Thresholds{Crap: 10, Dry: 0.8, JSX: 0.8},
		Dry:        Dry{MinLines: 4, MinNodes: 20},
		JSX:        JSX{MinElements: 4, MinNodes: 40},
		React: React{Split: true, Props: intp(7), BoolProps: intp(2), PassThrough: intp(3), State: intp(5), Effects: intp(3),
			Deps: intp(6), SetterEffects: intp(0), JSXDepth: intp(6), Nested: intp(0)},
		Refine: Refine{OwnCoverage: 0.8, OwnScore: 0.8, SamePath: 0.9},
		Mutants: Mutants{ConfirmSurvivors: true, ConfirmKills: true, CanaryRepeats: 1, React: true, Attribution: AttributionComplete, Engine: EngineMirrors, Scope: ScopeProject,
			MemoryFactor: 4, MinMemoryMB: 1024, Limits: LimitsPerTest},
		Measure: Measure{Inputs: []string{"go.work", "go.work.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
			"pnpm-workspace.yaml", "Cargo.lock", "poetry.lock", "uv.lock", "Pipfile.lock"}},
		Impact: Impact{Ignore: []string{"**/*.md", "docs/**"},
			FullRunOn: []string{"go.mod", "go.sum", "go.work", "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
				"pyproject.toml", "setup.cfg", "pytest.ini", "conftest.py", "tox.ini", "pom.xml", "build.gradle", "build.gradle.kts",
				"Cargo.toml", "Cargo.lock", "deps.edn", "vitest.config.*", "jest.config.*", "tsconfig.json", "fixtures/**", "testdata/**"}},
		Paths: Paths{Include: []string{}, Exclude: []string{}},
		Gates: defaultGates(),
		Store: Store{Keep: 20, MaxMB: 1024, Path: DefaultStorePath},
		Work:  Work{MaxMB: 4096},
	}
}

// Path is the default config file of a root.
func Path(root string) string { return filepath.Join(root, ".coderefinery", "config.json") }

// Error is a config problem (exit 1); Source names the file or --set.
type Error struct {
	Source string
	Msg    string
}

func (e *Error) Error() string { return e.Source + ": " + e.Msg }

// Load is Default, then the file at path (absent: defaults, unless
// required, i.e. passed with --config), then each "key=value" of sets, then
// Validate.
func Load(path string, required bool, sets []string) (Config, error) {
	cfg := Default()
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := decode(raw, &cfg); err != nil {
			return Config{}, &Error{path, err.Error()}
		}
	case errors.Is(err, os.ErrNotExist) && !required:
	default:
		return Config{}, &Error{path, "cannot read: " + unwrapPath(err)}
	}
	for _, kv := range sets {
		if err := cfg.Set(kv); err != nil {
			return Config{}, err
		}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, &Error{"config", err.Error()}
	}
	return cfg, nil
}

func unwrapPath(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// removed are the keys earlier versions read, with what replaces each: a
// config naming one is an error saying so, as any unknown key is.
var removed = map[string]string{
	"measure.test-command": "pass the test command after -- (coderefinery measure --suite NAME -- <command>)",
	// the gates section replaced the ratchet's keys (design-monorepo §11.3)
	"ratchet":          "use gates.findings",
	"ratchet.worsened": "use gates.findings.worsened",
	"gate":             "use gates",
	"gate.require":     "use gates.require",
	// measure --gate replaced the diff command and its base (design-monorepo §13.1)
	"diff":      "use coderefinery measure --base REF --gate",
	"diff.base": "use coderefinery measure --base REF --gate",
}

// removedKey is the error of a dotted key at or below a removed one; the
// longest removed key that matches names the replacement.
func removedKey(key string) error {
	best := ""
	for old := range removed {
		if (key == old || strings.HasPrefix(key, old+".")) && len(old) > len(best) {
			best = old
		}
	}
	if best == "" {
		return nil
	}
	return fmt.Errorf("%s was removed: %s", best, removed[best])
}

// removedIn is the error of a removed key the JSON object sets (the
// deepest one, so it names the most precise replacement).
func removedIn(raw []byte) error {
	var tree map[string]any
	if json.Unmarshal(raw, &tree) != nil {
		return nil // decode says what is wrong
	}
	olds := make([]string, 0, len(removed))
	for old := range removed {
		olds = append(olds, old)
	}
	sort.Slice(olds, func(i, j int) bool {
		return len(olds[i]) > len(olds[j]) || len(olds[i]) == len(olds[j]) && olds[i] < olds[j]
	})
	for _, old := range olds {
		node, segs := tree, strings.Split(old, ".")
		for i, seg := range segs {
			v, ok := node[seg]
			if !ok {
				break
			}
			if i == len(segs)-1 {
				return removedKey(old)
			}
			if node, ok = v.(map[string]any); !ok {
				break
			}
		}
	}
	return nil
}

// decode reads JSON into cfg over its current values; unknown keys and
// trailing data are errors.
func decode(raw []byte, cfg *Config) error {
	if err := removedIn(raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return cleanJSONError(err)
	}
	if dec.More() {
		return errors.New("trailing data after the JSON object")
	}
	return nil
}

// cleanJSONError says which key was wrong in the dotted form --set uses.
func cleanJSONError(err error) error {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		field := strings.ReplaceAll(te.Field, "GateRules.", "") // the embedded struct is not a key
		return fmt.Errorf("%s: want %s, got %s", field, jsonKind(te.Type.Kind().String()), te.Value)
	}
	msg := err.Error()
	if rest, ok := strings.CutPrefix(msg, "json: unknown field "); ok {
		return fmt.Errorf("unknown key %s", rest)
	}
	return errors.New(strings.TrimPrefix(msg, "json: "))
}

func jsonKind(k string) string {
	switch k {
	case "float64", "int":
		return "a number"
	case "bool":
		return "true or false"
	case "slice":
		return "a list"
	case "map", "struct":
		return "an object"
	case "ptr":
		return "a number or null"
	}
	return "a " + k
}

// Set applies one "dotted.key=value". The value is JSON when it parses as
// JSON (8, 0.75, true, null, ["a"], {"svc":"make test"}); otherwise it is a
// string, or for a list key a comma-separated list.
func (c *Config) Set(kv string) error {
	key, value, ok := strings.Cut(kv, "=")
	src := "--set " + kv
	if !ok || key == "" {
		return &Error{src, "want key=value"}
	}
	if err := removedKey(key); err != nil {
		return &Error{src, err.Error()}
	}
	tree, err := toTree(*c)
	if err != nil {
		return err
	}
	node, last, entry, err := walk(tree, key)
	if err != nil {
		return &Error{src, err.Error()}
	}
	v := parseValue(value, node[last])
	if _, isObject := v.(map[string]any); entry && !isObject {
		// a whole project or suite entry is an object: a key past an
		// unknown one ("core.mutaton.min") is not an entry name
		return &Error{src, "unknown key " + key}
	}
	node[last] = v
	raw, err := json.Marshal(tree)
	if err != nil {
		return err
	}
	next := Default()
	if err := decode(raw, &next); err != nil {
		return &Error{src, err.Error()}
	}
	*c = next
	return nil
}

// freeForm are the objects keyed by names (dirs, suites) rather than config
// keys: --set may add entries below them. The value is the keys an entry
// holds; they end an entry name of several dotted parts ("apps/web.v2").
var freeForm = map[string]map[string]bool{
	"gates.projects":          projectFields,
	"gates.projects.*.suites": gateFields,
	"projects":                {"mutants": true},
}

// walk finds the object holding key's last part in tree, creating
// free-form entries and the objects inside them on the way; entry says the
// last part is a whole project or suite entry. An unknown key outside an
// entry is an error; inside one, decoding catches it.
func walk(tree map[string]any, key string) (map[string]any, string, bool, error) {
	segs := strings.Split(key, ".")
	node, shape, inEntry := tree, "", false
	for i := 0; i < len(segs); i++ {
		part, partShape := segs[i], segs[i]
		fields, free := freeForm[shape]
		if free {
			j := i + 1
			for j < len(segs) && !fields[segs[j]] {
				j++
			}
			part, partShape, inEntry = strings.Join(segs[i:j], "."), "*", true
			i = j - 1
		}
		v, exists := node[part]
		if i == len(segs)-1 {
			if !exists && !inEntry {
				return nil, "", false, fmt.Errorf("unknown key %s", key)
			}
			return node, part, free, nil
		}
		childShape := strings.TrimPrefix(shape+"."+partShape, ".")
		next, ok := v.(map[string]any)
		if !ok {
			_, freeChild := freeForm[childShape]
			if !(inEntry && v == nil) && !(exists && v == nil && freeChild) {
				return nil, "", false, fmt.Errorf("unknown key %s", strings.Join(segs[:i+1], "."))
			}
			next = map[string]any{}
			node[part] = next
		}
		node, shape = next, childShape
	}
	return nil, "", false, fmt.Errorf("unknown key %s", key)
}

func toTree(c Config) (map[string]any, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	var tree map[string]any
	return tree, json.Unmarshal(raw, &tree)
}

func parseValue(value string, old any) any {
	var v any
	if json.Unmarshal([]byte(value), &v) == nil {
		return v
	}
	if _, isList := old.([]any); isList {
		out := []any{}
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return value
}

// Layers a gate may require (store layers).
var Layers = []string{"results", "coverage", "footprints", "mutants", "renders"}

// Validate checks ranges and enumerations.
func (c Config) Validate() error {
	var errs []string
	bad := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	if c.Thresholds.Crap <= 0 {
		bad("thresholds.crap must be > 0, got %v", c.Thresholds.Crap)
	}
	for k, v := range map[string]float64{"thresholds.dry": c.Thresholds.Dry, "thresholds.jsx": c.Thresholds.JSX,
		"refine.own-coverage": c.Refine.OwnCoverage, "refine.own-score": c.Refine.OwnScore, "refine.same-path": c.Refine.SamePath} {
		if v <= 0 || v > 1 {
			bad("%s must be in (0, 1], got %v", k, v)
		}
	}
	for k, v := range map[string]int{"dry.min-lines": c.Dry.MinLines, "dry.min-nodes": c.Dry.MinNodes,
		"jsx.min-elements": c.JSX.MinElements, "jsx.min-nodes": c.JSX.MinNodes, "store.keep": c.Store.Keep,
		"store.max-mb": c.Store.MaxMB, "work.max-mb": c.Work.MaxMB, "mutants.min-memory-mb": c.Mutants.MinMemoryMB} {
		if v < 1 {
			bad("%s must be ≥ 1, got %d", k, v)
		}
	}
	for k, v := range c.React.Limits() {
		if v != nil && *v < 0 {
			bad("react.%s must be ≥ 0 or null (off), got %d", k, *v)
		}
	}
	c.Gates.validate(bad)
	if a := c.Mutants.Attribution; a != AttributionComplete && a != AttributionOwnProjectFirst {
		bad(`mutants.attribution must be %q or %q, got %q`, AttributionComplete, AttributionOwnProjectFirst, a)
	}
	oneOf("mutants.engine", c.Mutants.Engine, false, bad, EngineMirrors, EngineSchemata)
	oneOf("mutants.scope", c.Mutants.Scope, false, bad, ScopeProject, ScopeCovered)
	if r := c.Mutants.CanaryRepeats; r < 0 || r > 10 {
		bad("mutants.canary-repeats must be 0 to 10, got %d", r)
	}
	if f := c.Mutants.MemoryFactor; f < 1 {
		bad("mutants.memory-factor must be ≥ 1, got %v", f)
	}
	oneOf("mutants.limits", c.Mutants.Limits, false, bad, LimitsPerTest, LimitsSuite)
	if v := c.Mutants.TimeoutOverheadS; v != nil && *v < 0 {
		bad("mutants.timeout-overhead-s must be ≥ 0 or null (measured), got %v", *v)
	}
	if v := c.Mutants.MemoryOverheadMB; v != nil && *v < 0 {
		bad("mutants.memory-overhead-mb must be ≥ 0 or null (measured), got %d", *v)
	}
	for dir, p := range c.Projects {
		if !IsProjectDir(dir) {
			bad("projects: %q must be a clean dir relative to the root", dir)
		}
		oneOf("projects."+dir+".mutants.engine", p.Mutants.Engine, true, bad, EngineMirrors, EngineSchemata)
		oneOf("projects."+dir+".mutants.scope", p.Mutants.Scope, true, bad, ScopeProject, ScopeCovered)
	}
	if strings.TrimSpace(c.Store.Path) == "" {
		bad("store.path must not be empty")
	}
	for _, in := range c.Measure.Inputs {
		if filepath.IsAbs(in) || strings.HasPrefix(in, "../") {
			bad("measure.inputs: %q must be relative to the root", in)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	sort.Strings(errs)
	return errors.New(strings.Join(errs, "; "))
}

// oneOf checks a two-valued mutants key (engine, scope, limits); unset is allowed
// below the top level (the top level's applies).
func oneOf(key, v string, unset bool, bad func(string, ...any), a, b string) {
	if v != a && v != b && (!unset || v != "") {
		bad(`%s must be %q or %q, got %q`, key, a, b, v)
	}
}

// Limits is the React metric limits by key (the --max-<key> flags of
// design-react §5); nil = off.
func (r React) Limits() map[string]*int {
	return map[string]*int{"props": r.Props, "bool-props": r.BoolProps, "pass-through": r.PassThrough, "state": r.State,
		"effects": r.Effects, "deps": r.Deps, "setter-effects": r.SetterEffects, "jsx-depth": r.JSXDepth, "nested": r.Nested,
		"elements": r.Elements, "inline-functions": r.InlineFunctions, "inline-objects": r.InlineObjects}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
