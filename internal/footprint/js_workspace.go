package footprint

// Bare specifiers of internal packages (docs/design-monorepo.md §8.3): a
// web test importing `@m/core` targets core's functions. The specifier is
// resolved through the node_modules workspace link to the package dir (no
// workspace manifest is read, §6.2), then the package's exports, module
// or main; the barrel reader (follow) takes it from there.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// resolveJSPackage is a bare specifier's source file, repo-relative, when
// a node_modules dir between dir and root links the package into the
// repo; "" for a dependency, a builtin or a package with no source file.
func resolveJSPackage(root, dir, spec string) string {
	name, sub := splitJSSpecifier(spec)
	if name == "" {
		return ""
	}
	root = filepath.Clean(root)
	for cur := filepath.Clean(dir); ; cur = filepath.Dir(cur) {
		if pkg, ok := discover.WorkspaceLink(filepath.Join(cur, "node_modules", filepath.FromSlash(name)), root); ok {
			return jsPackageFile(root, pkg, sub)
		}
		if cur == root || filepath.Dir(cur) == cur || !discover.IsRelativeTo(cur, root) {
			return ""
		}
	}
}

// splitJSSpecifier splits a bare specifier into the package name (with its
// scope) and the subpath ("" for the package itself); name is "" for a
// builtin (node:fs) or a malformed specifier.
func splitJSSpecifier(spec string) (name, sub string) {
	if spec == "" || strings.Contains(spec, ":") || strings.HasPrefix(spec, "/") || strings.HasPrefix(spec, "#") {
		return "", ""
	}
	parts := strings.SplitN(spec, "/", 3)
	if strings.HasPrefix(spec, "@") {
		if len(parts) < 2 || parts[1] == "" {
			return "", ""
		}
		name = parts[0] + "/" + parts[1]
		if len(parts) == 3 {
			sub = parts[2]
		}
		return name, sub
	}
	name = parts[0]
	if len(parts) > 1 {
		sub = strings.Join(parts[1:], "/")
	}
	return name, sub
}

// jsPackageFile is the source file of subpath sub ("" = the package) of
// the package at pkg: its exports entry, else (the package itself) module,
// main or index, else (a subpath) the file it names. A built entry under
// dist, build or out falls back to the same path under src.
func jsPackageFile(root, pkg, sub string) string {
	var manifest struct {
		Exports json.RawMessage `json:"exports"`
		Module  string          `json:"module"`
		Main    string          `json:"main"`
	}
	if raw, err := os.ReadFile(filepath.Join(pkg, "package.json")); err == nil {
		_ = json.Unmarshal(raw, &manifest)
	}
	key := "."
	if sub != "" {
		key = "./" + sub
	}
	var entries []string
	if target := jsExportsTarget(manifest.Exports, key); target != "" {
		entries = append(entries, target)
	} else if sub != "" {
		entries = append(entries, sub)
	} else {
		entries = append(entries, manifest.Module, manifest.Main, "index")
	}
	for _, e := range entries {
		if e == "" {
			continue
		}
		base := filepath.Join(pkg, filepath.FromSlash(e))
		if rel := jsSourceFile(root, base); rel != "" && !jsBuilt(rel) {
			return rel
		}
		if twin := jsSourceTwin(pkg, base); twin != "" {
			if rel := jsSourceFile(root, twin); rel != "" {
				return rel
			}
		}
	}
	return ""
}

// jsBuildDirs are the dirs a package's built entry points live in (the
// source walk prunes them: discover.SkipDirs).
var jsBuildDirs = map[string]bool{"dist": true, "build": true, "out": true}

// jsBuilt is whether a repo-relative file is a build output.
func jsBuilt(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if jsBuildDirs[part] {
			return true
		}
	}
	return false
}

// jsSourceTwin is base's path with its first build dir below pkg read as
// src, extension dropped (dist/index.js -> src/index); "" when base is not
// under a build dir.
func jsSourceTwin(pkg, base string) string {
	rel, err := filepath.Rel(pkg, base)
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 || !jsBuildDirs[parts[0]] {
		return ""
	}
	parts[0] = "src"
	twin := filepath.Join(pkg, filepath.FromSlash(strings.Join(parts, "/")))
	return strings.TrimSuffix(twin, filepath.Ext(twin))
}

// jsConditions are the export conditions read, in order: a source entry
// first, then the module and node ones; "types" never names code.
var jsConditions = []string{"source", "import", "module", "node", "require", "default"}

// jsExportsTarget is the path package.json's exports gives subpath key
// ("." or "./x"): a string (the package itself), a subpath map (exact
// keys, then "*" patterns), a conditions object, or an array of those; ""
// when exports does not name it.
func jsExportsTarget(exports json.RawMessage, key string) string {
	if len(exports) == 0 {
		return ""
	}
	var asMap map[string]json.RawMessage
	if json.Unmarshal(exports, &asMap) == nil {
		subpaths := false
		for k := range asMap {
			subpaths = subpaths || strings.HasPrefix(k, ".")
		}
		if !subpaths {
			if key != "." {
				return ""
			}
			return jsCondition(exports)
		}
		if v, ok := asMap[key]; ok {
			return jsCondition(v)
		}
		keys := make([]string, 0, len(asMap))
		for k := range asMap {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) }) // the longest pattern wins
		for _, k := range keys {
			before, after, ok := strings.Cut(k, "*")
			if !ok || !strings.HasPrefix(key, before) || !strings.HasSuffix(key, after) || len(key) < len(before)+len(after) {
				continue
			}
			if target := jsCondition(asMap[k]); target != "" {
				return strings.ReplaceAll(target, "*", key[len(before):len(key)-len(after)])
			}
		}
		return ""
	}
	if key != "." {
		return ""
	}
	return jsCondition(exports)
}

// jsCondition is the path a conditional exports value resolves to: a
// string, the first condition of jsConditions an object names, or the
// first entry of an array that resolves.
func jsCondition(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var list []json.RawMessage
	if json.Unmarshal(v, &list) == nil {
		for _, e := range list {
			if t := jsCondition(e); t != "" {
				return t
			}
		}
		return ""
	}
	var cond map[string]json.RawMessage
	if json.Unmarshal(v, &cond) != nil {
		return ""
	}
	for _, c := range jsConditions {
		if e, ok := cond[c]; ok {
			if t := jsCondition(e); t != "" {
				return t
			}
		}
	}
	return ""
}
