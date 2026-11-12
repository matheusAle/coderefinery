package measure

// Plan.Select per language (impact mode, docs/design-cli.md §4.4 step 3):
// the runner arguments that run only the selected tests, built from the
// same selectors mutant narrowing uses (internal/testplan).

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

//go:embed python/coderefinery_select.py
var pythonSelectPlugin []byte

// pytestSelectPlugin is the selection plugin's module name.
const pytestSelectPlugin = "coderefinery_select"

// pytestSelect is the selection plugin's pytest arguments and environment
// (the plugin's import path is the caller's), and write, which installs
// the plugin in dir and the selection under out: keys and files are
// canonical ids and test files, made rootdir-relative by trimming prefix.
func pytestSelect(dir, out, prefix string, keys, files []string) (args, env []string, write func() error) {
	trim := func(list []string) []string {
		out := make([]string, len(list))
		for i, s := range list {
			out[i] = strings.TrimPrefix(s, prefix)
		}
		return out
	}
	selection := filepath.Join(out, "select.json")
	write = func() error {
		raw, err := json.Marshal(map[string][]string{"ids": trim(keys), "files": trim(files)})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, pytestSelectPlugin+".py"), pythonSelectPlugin, 0o666); err != nil {
			return err
		}
		return os.WriteFile(selection, raw, 0o666)
	}
	return pytestPlugins(pytestSelectPlugin), []string{"CODEREFINERY_SELECT=" + selection}, write
}
