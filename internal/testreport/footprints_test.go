package testreport

import (
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/footprint"
)

func TestFootprintThresholdFlags(t *testing.T) {
	if o := ParseArgs(nil); o.Thresholds != footprint.Defaults {
		t.Errorf("defaults: %+v", o.Thresholds)
	}
	o := ParseArgs([]string{"--own-coverage", "0.5", "--own-score", "1", "--same-path", "0.75"})
	if want := (footprint.Thresholds{OwnCoverage: 0.5, OwnScore: 1, SamePath: 0.75}); o.ExitCode != 0 || o.Thresholds != want {
		t.Fatalf("%+v", o)
	}
	for msg, args := range map[string][]string{
		"--own-coverage requires a number from 0 to 1": {"--own-coverage", "80"},
		"--same-path requires a number from 0 to 1":    {"--same-path", "x"},
		"--own-score requires a value":                 {"--own-score"},
	} {
		if o := ParseArgs(args); o.ExitCode != 1 || o.Message != msg+"\n\n"+Help {
			t.Errorf("%v: %q", args, o.Message[:min(50, len(o.Message))])
		}
	}
}

func TestReportWithoutFootprintsHasNoFootprintKey(t *testing.T) {
	m := &Matrix{Kills: map[string][]int{}, Unattributed: map[string]int{}}
	if strings.Contains(RenderEDN(m, nil, nil, "case", ""), ":footprints") || strings.Contains(FormatReport(m, nil, nil, ""), "footprints") {
		t.Error("no footprints, no footprint output")
	}
	if got := RenderEDN(m, nil, nil, "case", " :footprints {}"); !strings.HasSuffix(got, ":unattributed {:timeout 0 :build 0} :footprints {}}\n") {
		t.Errorf("the key is the last one: %q", got)
	}
}
