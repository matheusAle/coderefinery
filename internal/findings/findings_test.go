package findings

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestKeysFollowTheDesignTable(t *testing.T) {
	cases := []struct {
		got  Key
		want string
	}{
		{CrapKey("src/shop/cart.py", "shop.cart.Cart", "total"), "crap:src/shop/cart.py#shop.cart.Cart/total"},
		{CrapKey("src/App.tsx", "App", "App#useEffect#1"), "crap:src/App.tsx#App/App#useEffect#1"},
		{PairKey(Dup, Ref("b.py", "m", "g"), Ref("a.py", "m", "f")), "dup:a.py#m/f|b.py#m/g"},
		{PairKey(Dup, Ref("a.py", "m", "f"), Ref("b.py", "m", "g")), "dup:a.py#m/f|b.py#m/g"},
		{ReactKey("src/Card.tsx", "Card", "props"), "react:src/Card.tsx#Card#props"},
		{MutantKey(Survivor, "src/calc.py", "calc", "add", "arith", "+", "-", 0), "survivor:src/calc.py#calc/add#arith:+→-#0"},
		{TestKey(ZeroKill, "tests/test_x.py::test_rate[gold]"), "zero-kill:tests/test_x.py::test_rate[gold]"},
		{AdviceKey(Arm, "src/calc.py#calc/add#if:false"), "arm:src/calc.py#calc/add#if:false"},
		{LoggedKey(LoggedError, "apps/web", "cannot reserve <n> items"), "logged-error:apps/web#cannot reserve <n> items"},
		{LoggedKey(Swallowed, ".", "panic: boom"), "swallowed:.#panic: boom"},
	}
	for _, c := range cases {
		if string(c.got) != c.want {
			t.Errorf("key = %q, want %q", c.got, c.want)
		}
		if err := c.got.Validate(); err != nil {
			t.Errorf("%q: %v", c.got, err)
		}
	}
}

func TestKeyPartsAndShort(t *testing.T) {
	k := TestKey(Shadowed, "pkg::TestA")
	if k.Kind() != Shadowed || k.Subject() != "pkg::TestA" {
		t.Fatalf("kind %q subject %q", k.Kind(), k.Subject())
	}
	// sha256("shadowed:pkg::TestA") starts with these 8 hex digits; pinned so
	// a short id printed today still resolves after an upgrade.
	if got := k.Short(); got != "455a1c5e" || len(got) != ShortLen {
		t.Fatalf("short = %q", got)
	}
	if k.Short() != Key("shadowed:pkg::TestA").Short() {
		t.Fatal("short id is not deterministic")
	}
	for _, bad := range []Key{"nokind", "bogus:x", "crap:"} {
		if bad.Validate() == nil {
			t.Errorf("%q validated", bad)
		}
	}
}

func TestKindTableMatchesDesignGates(t *testing.T) {
	gates := map[Kind]bool{}
	for _, k := range Kinds() {
		if k.Severity() == Gate {
			gates[k] = true
		}
	}
	want := map[Kind]bool{Crap: true, Dup: true, JSX: true, React: true, DupTest: true, Survivor: true, LostGuard: true, ZeroKill: true, Shadowed: true,
		LoggedError: true, LoggedWarning: true, Swallowed: true}
	if !reflect.DeepEqual(gates, want) {
		t.Fatalf("gate kinds = %v, want %v", gates, want)
	}
	if Crap.Layer() != Assay || Survivor.Layer() != Refine || Kind("x").Layer() != "" {
		t.Fatal("layers")
	}
	if !Crap.Valued() || Survivor.Valued() {
		t.Fatal("valued")
	}
}

func TestResolve(t *testing.T) {
	a := CrapKey("a.go", "p", "F")
	b := CrapKey("b.go", "p", "G")
	keys := []Key{a, b}
	if got, err := Resolve(string(a.Short()), keys); err != nil || got != a {
		t.Fatalf("short: %q %v", got, err)
	}
	if got, err := Resolve(string(b.Short())[:4], keys); err != nil || got != b {
		t.Fatalf("prefix: %q %v", got, err)
	}
	if got, err := Resolve(string(a), keys); err != nil || got != a {
		t.Fatalf("full: %q %v", got, err)
	}
	other := CrapKey("gone.go", "p", "H")
	if got, err := Resolve(string(other), keys); err != nil || got != other {
		t.Fatalf("absent full key resolves to itself: %q %v", got, err)
	}
	if _, err := Resolve("zzzz", keys); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("no match: %v", err)
	}
	if _, err := Resolve("ab", keys); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("too short: %v", err)
	}
	// Two keys sharing a 4-digit prefix: find one by brute force.
	var c, d Key
	seen := map[Short]Key{}
	for i := 0; c == ""; i++ {
		k := CrapKey("f.go", "p", string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)))
		p := k.Short()[:4]
		if prev, ok := seen[p]; ok {
			c, d = prev, k
		}
		seen[p] = k
	}
	if _, err := Resolve(string(c.Short()[:4]), []Key{c, d}); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("ambiguous: %v", err)
	}
	if got, err := Resolve(string(c.Short()), []Key{c, d}); err != nil || got != c {
		t.Fatalf("full short disambiguates: %q %v", got, err)
	}
}

func TestFillAndJSON(t *testing.T) {
	f := Finding{Key: CrapKey("src/a.py", "a", "f"), File: "src/a.py", Line: 12, Value: 14.5, Threshold: 10, Over: true,
		Detail: json.RawMessage(`{"cc":5,"coverage":0.2}`)}
	if err := f.Fill(); err != nil {
		t.Fatal(err)
	}
	if f.Kind != Crap || f.Layer != Assay || f.Severity != Gate || f.Short != f.Key.Short() || !f.Gates() {
		t.Fatalf("filled: %+v", f)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"crap","key":"crap:src/a.py#a/f","short":"` + string(f.Short) + `","layer":"assay","severity":"gate",` +
		`"file":"src/a.py","line":12,"value":14.5,"threshold":10,"over":true,"detail":{"cc":5,"coverage":0.2}}`
	if string(raw) != want {
		t.Fatalf("json\n got %s\nwant %s", raw, want)
	}
	var back Finding
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, f) {
		t.Fatalf("round trip\n got %+v\nwant %+v", back, f)
	}

	wrong := Finding{Kind: Dup, Key: f.Key}
	if wrong.Fill() == nil {
		t.Fatal("kind/key mismatch accepted")
	}
	notObj := Finding{Key: f.Key, Detail: json.RawMessage(`[1]`)}
	if notObj.Fill() == nil {
		t.Fatal("non-object detail accepted")
	}
	advice := Finding{Key: AdviceKey(Retested, "t::x"), Over: true}
	if err := advice.Fill(); err != nil || advice.Gates() {
		t.Fatalf("advice gates: %+v %v", advice, err)
	}
}

func TestSortAndIndex(t *testing.T) {
	mk := func(k Key, v float64) Finding {
		f := Finding{Key: k, Value: v, Over: true}
		if err := f.Fill(); err != nil {
			t.Fatal(err)
		}
		return f
	}
	fs := []Finding{
		mk(AdviceKey(Arm, "x"), 0),
		mk(CrapKey("a", "n", "low"), 11),
		mk(CrapKey("a", "n", "high"), 30),
		mk(TestKey(ZeroKill, "t1"), 0),
	}
	Sort(fs)
	var got []Key
	for _, f := range fs {
		got = append(got, f.Key)
	}
	want := []Key{"crap:a#n/high", "crap:a#n/low", "zero-kill:t1", "arm:x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sorted %v", got)
	}
	idx := Index(fs)
	if len(idx) != 4 || idx["crap:a#n/high"].Value != 30 {
		t.Fatalf("index %v", idx)
	}
}

func TestClassifyRatchet(t *testing.T) {
	crap := func(v float64) *Finding {
		f := &Finding{Key: CrapKey("p.py", "p", "parse"), Value: v, Threshold: 10, Over: v >= 10}
		if err := f.Fill(); err != nil {
			t.Fatal(err)
		}
		return f
	}
	surv := &Finding{Key: MutantKey(Survivor, "p.py", "p", "parse", "cmp", "<", "<=", 0), Over: true}
	if err := surv.Fill(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		base, head *Finding
		want       Status
	}{
		{"new offender", nil, crap(14), New},
		{"pushed over", crap(8), crap(11), New},
		{"fixed", crap(12), crap(9), Fixed},
		{"removed", crap(12), nil, Fixed},
		{"worsened", crap(12), crap(30), Worsened},
		{"improved but still over", crap(30), crap(12), Improved},
		{"same", crap(12), crap(12), Unchanged},
		{"never over", crap(5), crap(6), ""},
		{"unvalued kinds never worsen", surv, surv, Unchanged},
		{"new survivor", nil, surv, New},
	}
	for _, c := range cases {
		if got := Classify(c.base, c.head); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
