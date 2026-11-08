package branch

import (
	"testing"
)

func TestArmTexts(t *testing.T) {
	for label, want := range map[string]string{
		"true": "true arm never taken", "body": "body never entered", "exit": "exit never taken",
		"case 2": "case 2 never matched", "default": "default never matched", "handler": "handler never entered",
		"no match": "case always matched", "error": "error arm never taken", "operand 3": "operand 3 never evaluated",
	} {
		if got := ArmText(Arm{Label: label}); got != want {
			t.Errorf("%s: %q", label, got)
		}
	}
}
