package measure

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testutil"
)

func TestRendersApplyToMeasuredJSModulesThatDependOnReact(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "app", "package.json"), `{"dependencies":{"react":"19.0.0"}}`)
	testutil.WriteFile(t, filepath.Join(root, "lib", "package.json"), `{"devDependencies":{"vitest":"3.0.0"}}`)
	testutil.WriteFile(t, filepath.Join(root, "peer", "package.json"), `{"peerDependencies":{"react":">=18"}}`)
	mk := func(lang, dir string) *job {
		return &job{env: Env{Root: root, Module: Module{Lang: lang, Dir: filepath.Join(root, dir), Rel: dir}}}
	}
	cases := []struct {
		j      *job
		action string
		want   bool
	}{
		{mk("typescript", "app"), ActionRan, true},
		{mk("typescript", "app"), ActionReused, true},
		{mk("typescript", "peer"), ActionRan, true},
		{mk("typescript", "lib"), ActionRan, false},     // no react
		{mk("typescript", "app"), ActionCannot, false},  // never measured
		{mk("typescript", "app"), ActionSkipped, false}, // --changed, nothing stored
		{mk("python", "app"), ActionRan, false},         // not a JS/TS module
		{mk("typescript", "missing"), ActionRan, false}, // no package.json
	}
	for _, c := range cases {
		if got := profiled(c.j, c.action); got != c.want {
			t.Errorf("profiled(%s %s, %s) = %v, want %v", c.j.env.Module.Lang, c.j.env.Module.Rel, c.action, got, c.want)
		}
	}
}

func TestRendersNeedVitestOrJest(t *testing.T) {
	j := &job{env: Env{Root: t.TempDir(), Module: Module{Lang: "typescript", Rel: "."}}, plan: &Plan{Tool: "mocha"}}
	status, note, rows := profileModule(j, false, io.Discard, io.Discard)
	if status != store.RunError || note != "renders need Vitest or Jest (the module runs mocha)" || rows != nil {
		t.Fatalf("profileModule = %s %q %v", status, note, rows)
	}
}
