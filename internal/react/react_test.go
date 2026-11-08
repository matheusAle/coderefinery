package react

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func analyze(t *testing.T, path, src string) File {
	t.Helper()
	f, err := newResolver("/project").analyzeSource(src, path, "/project")
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return f
}

func unitNamed(t *testing.T, f File, name string) Unit {
	t.Helper()
	for _, u := range f.Units {
		if u.Name == name {
			return u
		}
	}
	t.Fatalf("no unit %q in %+v", name, f.Units)
	return Unit{}
}

// entryCC maps entry name -> "kind CC" for compact, exact comparisons.
func entryCC(f File) map[string]string {
	out := map[string]string{}
	for _, e := range f.Entries {
		out[e.Name] = e.Kind + " " + strconv.Itoa(e.Complexity)
	}
	return out
}

func unitNames(f File) []string {
	var out []string
	for _, u := range f.Units {
		out = append(out, u.Kind+" "+u.Name)
	}
	return out
}

func TestDetectsFunctionComponentsWrappersAndHooks(t *testing.T) {
	f := analyze(t, "src/ui.tsx", `
import React, { memo, forwardRef } from "react";
export function Plain() { return <div />; }
export const Arrow = () => <span />;
const Memo = memo(function Inner() { return <i />; });
const Ref = React.forwardRef<HTMLButtonElement, {}>((props, ref) => <button ref={ref} />);
const Both = React.memo(forwardRef((p, r) => (<b />)));
const lower = () => <div />;
function NotJSX() { return 1; }
function useThing() { return 1; }
const useOther = () => { };
function factory() { return function Hidden() { return <p />; }; }
class Klass extends React.Component { render() { return <div />; } }
export default function () { return <i />; }
`)
	want := []string{"component Plain", "component Arrow", "component Memo", "component Ref",
		"component Both", "hook useThing", "hook useOther"}
	if got := unitNames(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("units = %v, want %v", got, want)
	}
	// smoke: every unit has its body entry, in the file's namespace
	for _, e := range f.Entries {
		if e.Namespace != "ui" || e.Path != "src/ui.tsx" || e.Kind == "" {
			t.Errorf("entry %+v", e)
		}
	}
}

func TestHookCallbacksAndHandlersAreSeparateEntries(t *testing.T) {
	f := analyze(t, "Cart.tsx", `
export function Cart({ items, onPay }) {
  const [n, setN] = useState(() => (items ? 1 : 0));
  useEffect(() => { if (n > 1 && items) { setN(0); } }, [n]);
  useEffect(() => () => {}, []);
  const total = useMemo(() => items.reduce((a, b) => a + (b.price ?? 0), 0), [items]);
  const onSubmit = (e) => { if (e) onPay(total); };
  function onReset() { for (const i of items) {} }
  return (
    <form onSubmit={onSubmit}>
      <button onClick={() => (n ? setN(1) : setN(2))} />
      <button onClick={() => setN(3)} />
    </form>
  );
}
`)
	want := map[string]string{
		"Cart":             "component 1",
		"Cart#useState#1":  "callback 2",
		"Cart#useEffect#1": "callback 3",
		"Cart#useEffect#2": "callback 1",
		"Cart#useMemo#1":   "callback 2",
		"Cart.onSubmit":    "handler 2",
		"Cart.onReset":     "handler 2",
		"Cart.onClick":     "handler 2",
		"Cart.onClick#2":   "handler 1",
	}
	if got := entryCC(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("entries = %v\nwant      %v", got, want)
	}
	u := unitNamed(t, f, "Cart")
	if u.Render != 1 || u.Logic != 1 || u.Cost.InlineFunctions != 2 {
		t.Fatalf("decisions of callbacks leaked into Cart: %+v", u)
	}
	// smoke: entries are in source order with their own line spans
	if f.Entries[0].Name != "Cart" || f.Entries[1].StartLine != 3 || f.Entries[len(f.Entries)-1].Name != "Cart.onClick#2" {
		t.Fatalf("order: %+v", f.Entries)
	}
}

func TestRenderAndLogicComplexitySplit(t *testing.T) {
	f := analyze(t, "List.tsx", `
export function List({ items, user, loading }) {
  const label = user?.name ?? "anon";
  const visible = items.filter((i) => i.ok || i.pinned);
  if (loading) return <Spinner />;
  if (!user) {
    return null;
  }
  if (label) { console.log(label); }
  return (
    <ul>
      {visible.length > 0 && visible.map((i) => <li key={i.id}>{i.done ? "x" : "-"}</li>)}
    </ul>
  );
}
`)
	u := unitNamed(t, f, "List")
	// render: 2 early returns, &&, .map, ternary; logic: ?., ??, ||, if (no return)
	if u.Render != 6 || u.Logic != 5 {
		t.Fatalf("render/logic = %d/%d, want 6/5", u.Render, u.Logic)
	}
	// CC is crap's: every decision but .map (1 + 4 render + 4 logic)
	if got := entryCC(f)["List"]; got != "component 9" {
		t.Fatalf("List = %s", got)
	}
}

func TestNestedComponentsAreUnitsOfTheirOwn(t *testing.T) {
	f := analyze(t, "Outer.tsx", `
export function Outer({ rows }) {
  const Row = memo(({ r }) => <li onClick={() => r.go()}>{r.a ? 1 : 2}</li>);
  function Header() { return <h1 />; }
  const helper = (x) => (x ? <b /> : null);
  return <ul><Header />{rows.map((r) => <Row r={r} />)}</ul>;
}
`)
	if got := unitNames(f); !reflect.DeepEqual(got, []string{"component Outer", "component Outer.Row", "component Outer.Header"}) {
		t.Fatalf("units = %v", got)
	}
	want := map[string]string{
		"Outer": "component 1", "Outer.Row": "component 2", "Outer.Row.onClick": "handler 1",
		"Outer.Header": "component 1", "Outer.helper": "handler 2",
	}
	if got := entryCC(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("entries = %v", got)
	}
	outer := unitNamed(t, f, "Outer")
	if outer.Cost != (Cost{Depth: 2, Elements: 3, Nested: 2}) {
		t.Fatalf("outer cost = %+v", outer.Cost)
	}
}

func TestPropsFromDestructuringAndInFileTypes(t *testing.T) {
	f := analyze(t, "Panel.tsx", `
interface Base { id: string; hidden?: boolean }
interface PanelProps extends Base {
  title: string;
  dark: boolean;
  mode?: true | false;
  onOpen: () => void;
  render(): void;
  "data-x"?: string;
}
type Alias = PropsWithChildren<{ a: number; b?: boolean }> & { c: string };
export function Panel({ title, dark = false, extra = true, onClose, "quoted": q, ...rest }: PanelProps) { return <div />; }
export const Aliased = ({ a }: Alias) => <div />;
export const Inline = ({ x, y }: { x: boolean; y?: () => void }) => <div />;
export const Omitted = ({ x }: Omit<PanelProps, "dark">) => <div />;
export const Typed: React.FC<PanelProps> = (props) => <div />;
`)
	cases := map[string]Props{
		// type: id hidden title dark mode onOpen render data-x; destructured extras: extra onClose quoted
		"Panel":   {Count: 11, Boolean: 4, Optional: 5, Callback: 3, Rest: true},
		"Aliased": {Count: 4, Boolean: 1, Optional: 2}, // a b c + PropsWithChildren's children?
		"Inline":  {Count: 2, Boolean: 1, Optional: 1, Callback: 1},
		"Omitted": {Count: 8, Boolean: 2, Optional: 3, Callback: 2}, // PanelProps' 8 members - dark + x
		"Typed":   {Count: 8, Boolean: 3, Optional: 3, Callback: 2},
	}
	for name, want := range cases {
		if got := unitNamed(t, f, name).Props; !reflect.DeepEqual(got, want) {
			t.Errorf("%s props = %+v, want %+v", name, got, want)
		}
	}
}

func TestPropsReadThroughAPropsParameter(t *testing.T) {
	f := analyze(t, "P.tsx", `
export function P(props) {
  const { a, b } = props;
  return <div title={props.c} {...props}>{a}{b}</div>;
}
`)
	if got := unitNamed(t, f, "P").Props; !reflect.DeepEqual(got, Props{Count: 3, Rest: true}) {
		t.Fatalf("props = %+v", got)
	}
}

func TestPassThroughPropsAreOnlyForwardedToChildComponents(t *testing.T) {
	f := analyze(t, "D.tsx", `
export function D({ user, theme, onLogout, value, size }) {
  const big = size > 2;
  return (
    <Layout user={user} theme={theme} onLogout={onLogout} size={size}>
      <input value={value} className={theme} />
      <ui.Menu onLogout={onLogout} />
    </Layout>
  );
}
export function L(props) {
  return <Side user={props.user} theme={props.theme}>{props.theme}</Side>;
}
`)
	// theme is also read on a DOM element, size in logic; value goes to a DOM element
	if got := unitNamed(t, f, "D").Props.PassThrough; !reflect.DeepEqual(got, []string{"onLogout", "user"}) {
		t.Fatalf("D pass-through = %v", got)
	}
	if got := unitNamed(t, f, "L").Props.PassThrough; !reflect.DeepEqual(got, []string{"user"}) {
		t.Fatalf("L pass-through = %v", got)
	}
}

func TestHookMetrics(t *testing.T) {
	f := analyze(t, "useForm.ts", `
export function useForm(source) {
  const [a, setA] = useState(0);
  const [b, setB] = React.useState(1);
  const [c] = useState();
  const ref = useRef();
  useEffect(() => setA(source.a), [source.a]);
  useEffect(() => { if (source.b) { setB(1); } else setA(2); }, [source.b, source]);
  useLayoutEffect(() => { setA(1); ref.current = 2; }, []);
  React.useEffect(() => { setA(1); return () => setB(0); });
  useMemo(() => a + b, [a, b, c, source, ref, 1, 2]);
  useCallback(() => notASetter(1), [a]);
}
`)
	want := Hooks{State: 3, Effects: 4, MaxDeps: 7, SetterEffects: 2}
	if got := unitNamed(t, f, "useForm").Hooks; got != want {
		t.Fatalf("hooks = %+v, want %+v", got, want)
	}
}

func TestRenderCostCounts(t *testing.T) {
	f := analyze(t, "C.tsx", `
export const C = ({ rows }) => (
  <>
    <div style={{ a: 1 }} data-list={[1, 2]} className={cx({ a: true })} onClick={() => go()}>
      <section>
        {rows.map((r) => (
          <p key={r} onMouseEnter={function () {}}><b><i /></b></p>
        ))}
      </section>
    </div>
  </>
);
`)
	want := Cost{Depth: 5, Elements: 5, InlineFunctions: 2, InlineObjects: 2}
	if got := unitNamed(t, f, "C").Cost; got != want {
		t.Fatalf("cost = %+v, want %+v", got, want)
	}
}

func f64(v float64) *float64 { return &v }

func TestCheckAppliesLimitsAndTheCrapGate(t *testing.T) {
	units := []Unit{
		{Name: "Big", Namespace: "n", Kind: KindComponent, Props: Props{Count: 8, Boolean: 3}, Cost: Cost{Depth: 7, Nested: 1}},
		{Name: "Ok", Namespace: "n", Kind: KindComponent, Props: Props{Count: 7, Boolean: 2}, Cost: Cost{Depth: 6}},
	}
	entries := []Entry{
		{Name: "Big", Namespace: "n", Complexity: 3, Crap: f64(10)},
		{Name: "Ok", Namespace: "n", Complexity: 3, Crap: f64(9.99)},
		{Name: "Raw", Namespace: "n", Complexity: 10},
		{Name: "Raw2", Namespace: "n", Complexity: 9},
	}
	l := DefaultLimits()
	l.Max["jsx-depth"] = -1
	var got []string
	for _, v := range Check(units, entries, l) {
		got = append(got, v.Name+" "+violationText(v))
	}
	want := []string{
		"Big crap 10.0 >= 10.0",
		"Raw complexity 10 >= 10.0 (no coverage)",
		"Big props 8 > 7",
		"Big boolean-props 3 > 2",
		"Big nested-components 1 > 0",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("violations =\n%v\nwant\n%v", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	sorted := SortUnits([]Unit{units[1], units[0]}, Check(units, entries, l))
	if sorted[0].Name != "Big" {
		t.Fatalf("worst unit first: %v", sorted)
	}
}

// violationText is a violation as one line: "props 8 > 7".
func violationText(v Violation) string {
	switch v.Metric {
	case "crap":
		return fmt.Sprintf("crap %.1f >= %.1f", v.Value, v.Limit)
	case "complexity":
		return fmt.Sprintf("complexity %d >= %.1f (no coverage)", int(v.Value), v.Limit)
	}
	return fmt.Sprintf("%s %d > %d", v.Metric, int(v.Value), int(v.Limit))
}
