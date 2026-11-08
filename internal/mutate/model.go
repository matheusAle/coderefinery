package mutate

// Mutation sites and per-function counts (upstream mutator/model.py).

import "sort"

// Site is one replacement inside a function crapper scores.
type Site struct {
	File       string
	Namespace  string
	FormID     string
	Name       string
	Line       int
	Start, End int // UTF-8 byte offsets into the file, end exclusive
	Original   string
	Mutant     string
	Category   string
	ID         string // mutation id (the :outcomes key)
	AnchorLine int    // line its statement starts on
	Label      string // react operators: the description (react_sites.go)
}

// Description is "delete <orig>" or "<orig> -> <mutant>"; a React
// operator's site describes itself (`drop render <X/>`).
func (s Site) Description() string {
	if s.Label != "" {
		return s.Label
	}
	if s.Mutant == "" {
		return "delete " + s.Original
	}
	return s.Original + " -> " + s.Mutant
}

type formKey struct{ Namespace, ID string }

// History is the previous results for one source file.
type History struct {
	Forms    map[formKey]string // prior digest
	Outcomes map[string]string  // mutation id -> killed|survived
}

func sortStable[T any](s []T, less func(a, b T) bool) {
	sort.SliceStable(s, func(i, j int) bool { return less(s[i], s[j]) })
}
