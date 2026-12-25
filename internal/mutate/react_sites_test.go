package mutate

import (
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/lang"
)

// reactSite is the part of a RawSite each operator decides.
type reactSite struct {
	Line, Start, End        int
	Original, Mutant, Label string
}

func reactOnly(t *testing.T, source, path string) []reactSite {
	t.Helper()
	var out []reactSite
	for _, s := range discoverRaw(source, "typescript", path, true) {
		if s.Category == "react" {
			out = append(out, reactSite{s.Line, s.Start, s.End, s.Original, s.Mutant, s.Label})
		}
	}
	return out
}

// checkSpans is the smoke check: every site's bytes are its original, and
// the mutated file still parses (a mutant must not be a syntax error).
func checkSpans(t *testing.T, source, path string, sites []reactSite) {
	t.Helper()
	for _, s := range sites {
		if got := source[s.Start:s.End]; got != s.Original {
			t.Errorf("%s: bytes %d..%d are %q, not %q", s.Label, s.Start, s.End, got, s.Original)
		}
		mutated := applySite([]byte(source), s.Start, s.End, s.Mutant)
		if _, err := lang.Parse(grammarFor("typescript", path), mutated); err != nil {
			t.Errorf("%s: mutant does not parse: %v\n%s", s.Label, err, mutated)
		}
	}
}

const panelTSX = `export function Panel({ open, items, onPick }: Props) {
  useEffect(() => sync(open), [open, items.length]);
  const total = React.useMemo(() => sum(items), [items]);
  return (
    <section key="s" className="p" style={{ gap: 1 }} {...rest} hidden aria-label="panel">
      {open && (<Body total={total} />)}
      {open || <Empty />}
      {items.length ? <List items={items} onPick={onPick} /> : <>none</>}
      {open ? "yes" : "no"}
      <button onClick={() => {}} onBlur={done}>Go</button>
    </section>
  );
}
`

func TestReactOperatorsFindExactSites(t *testing.T) {
	got := reactOnly(t, panelTSX, "src/Panel.tsx")
	want := []reactSite{
		{2, 87, 93, "open, ", "", "drop dep open from useEffect"},
		{2, 91, 105, ", items.length", "", "drop dep items.length from useEffect"},
		{3, 158, 163, "items", "", "drop dep items from useMemo"},
		{5, 242, 248, "hidden", "", "drop prop hidden from <section>"},
		{5, 249, 267, `aria-label="panel"`, "", "drop prop aria-label from <section>"},
		{6, 276, 308, "open && (<Body total={total} />)", "false", "drop render <Body/>"},
		{6, 276, 308, "open && (<Body total={total} />)", "(<Body total={total} />)", "always render <Body/>"},
		{6, 291, 304, "total={total}", "", "drop prop total from <Body/>"},
		{8, 358, 408, "<List items={items} onPick={onPick} /> : <>none</>",
			"<>none</> : <List items={items} onPick={onPick} />", "swap ternary <List/> : <>"},
		{8, 364, 377, "items={items}", "", "drop prop items from <List/>"},
		{8, 386, 392, "onPick", "() => {}", "noop onPick"},
		{10, 479, 483, "done", "() => {}", "noop onBlur"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sites:\n%#v\nwant:\n%#v", got, want)
	}
	checkSpans(t, panelTSX, "src/Panel.tsx", got)
}

func TestReactOperatorsSkipWhatTheyLeaveAlone(t *testing.T) {
	// key / className / style / spreads are not dropped; `||` is not a
	// conditional render; a ternary with no JSX branch is not swapped; a
	// handler that already is `() => {}` has no no-op mutant; a string
	// handler value is not an expression.
	got := reactOnly(t, `function A({ open }) {
  return <div key="k" className="c" style={{ a: 1 }} {...open} onClick={() => {}} onKeyDown="x">
    {open || <B />}{open ? 1 : 2}{open ?? <C />}
  </div>;
}
`, "a.jsx")
	if len(got) != 0 {
		t.Fatalf("want no React sites, got %#v", got)
	}
}

func TestReactDependencyRemovalKeepsTheArrayWellFormed(t *testing.T) {
	src := `import { useCallback, useEffect, useLayoutEffect, useState } from "react";
function useX(a, b, c) {
  useCallback(() => a, [a]);
  useLayoutEffect(() => {}, [a, b, c]);
  useState(() => [a, b]);
  useEffect(() => {});
  other(() => {}, [a]);
}
`
	got := reactOnly(t, src, "src/useX.ts")
	want := []reactSite{
		{3, 124, 125, "a", "", "drop dep a from useCallback"},
		{4, 158, 161, "a, ", "", "drop dep a from useLayoutEffect"},
		{4, 161, 164, "b, ", "", "drop dep b from useLayoutEffect"},
		{4, 162, 165, ", c", "", "drop dep c from useLayoutEffect"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sites:\n%#v\nwant:\n%#v", got, want)
	}
	checkSpans(t, src, "src/useX.ts", got)
	mutated := make([]string, len(got))
	for i, s := range got {
		mutated[i] = strings.Split(string(applySite([]byte(src), s.Start, s.End, s.Mutant)), "\n")[got[i].Line-1]
	}
	if !reflect.DeepEqual(mutated, []string{
		"  useCallback(() => a, []);",
		"  useLayoutEffect(() => {}, [b, c]);",
		"  useLayoutEffect(() => {}, [a, c]);",
		"  useLayoutEffect(() => {}, [a, b]);",
	}) {
		t.Fatalf("mutated lines %q", mutated)
	}
}

func TestReactLabelsShortenLongBranchesAndDeps(t *testing.T) {
	src := `function A({ v }) {
  useMemo(() => v, [v.aVeryLongPropertyName.anotherVeryLongPropertyName]);
  return v ? <B /> : renderFallback(v,
    "with a long argument");
}
`
	var labels []string
	for _, s := range reactOnly(t, src, "a.tsx") {
		labels = append(labels, s.Label)
	}
	if !reflect.DeepEqual(labels, []string{
		"drop dep v.aVeryLongPropertyName.anotherVeryLong… from useMemo",
		`swap ternary <B/> : renderFallback(v, "with a long argument…`,
	}) {
		t.Fatalf("labels %q", labels)
	}
}

func TestReactSitesBelongToCrapperFormsAndKeepTheIDShape(t *testing.T) {
	root := tempRoot(t)
	src := "export function Cart({ ok, onGo }) {\n  return <div>{ok && <p>ok</p>}<b onClick={onGo} /></div>;\n}\n"
	plain := sitesOf(t, root, "src/Cart.tsx", src)
	path := writeFile(t, root+"/src/Cart.tsx", src)
	u := newFileUnit(src, path, root, "src/Cart.tsx")
	u.react = true
	withReact := u.sites()

	var descriptions, ids []string
	for _, s := range withReact {
		descriptions = append(descriptions, s.Description())
		if s.Category == "react" {
			ids = append(ids, s.ID)
		}
		if s.FormID != "defn/Cart" || s.Namespace != "Cart" {
			t.Errorf("%s owned by %s %s", s.Description(), s.Namespace, s.FormID)
		}
	}
	if !reflect.DeepEqual(descriptions, []string{"drop render <p>", "always render <p>", "&& -> ||", "noop onClick"}) {
		t.Fatalf("descriptions %q", descriptions)
	}
	if !reflect.DeepEqual(ids, []string{
		`["src/Cart.tsx","Cart","defn/Cart",52,67,"ok && <p>ok</p>","false"]`,
		`["src/Cart.tsx","Cart","defn/Cart",52,67,"ok && <p>ok</p>","<p>ok</p>"]`,
		`["src/Cart.tsx","Cart","defn/Cart",80,84,"onGo","() => {}"]`,
	}) {
		t.Fatalf("ids %q", ids)
	}
	// Without --react the sites are the upstream ones, nothing more.
	if len(plain) != 1 || plain[0].Description() != "&& -> ||" || plain[0].Label != "" {
		t.Fatalf("default sites %+v", plain)
	}
}

func TestReactOperatorsIgnoreOtherLanguages(t *testing.T) {
	if got := discoverRaw("def f(a):\n    return a and b\n", "python", "a.py", true); len(got) != 1 || got[0].Category != "logical" {
		t.Fatalf("python sites %+v", got)
	}
}

// The React operators apply to files that use React: JSX, or an import of
// react (a hooks file). A plain module calling its own useEffect, or with a
// ternary, gets only the usual operators.
func TestReactOperatorsNeedJSXOrAReactImport(t *testing.T) {
	plain := "export function useEffect(f: () => void, deps: number[]) { f(); }\nexport function g(a: number, b: number) {\n  useEffect(() => g(a, b), [a, b]);\n  return a ? 1 : 2;\n}\n"
	if got := reactOnly(t, plain, "src/g.ts"); len(got) != 0 {
		t.Fatalf("React sites in a plain module: %+v", got)
	}
	hooks := "import { useEffect } from \"react\";\n" + plain[strings.Index(plain, "export function g"):]
	if got := reactOnly(t, hooks, "src/useG.ts"); len(got) != 2 || got[0].Label != "drop dep a from useEffect" {
		t.Fatalf("hooks file sites: %+v", got)
	}
	if got := reactOnly(t, panelTSX, "src/Panel.tsx"); len(got) == 0 {
		t.Fatal("a JSX file without an import (automatic runtime) keeps its React sites")
	}
	if !importsReact.MatchString(`const R = require("react/jsx-runtime")`) || importsReact.MatchString(`import x from "react-router"`) {
		t.Error("importsReact: require of react/... matches, react-router does not")
	}
}
