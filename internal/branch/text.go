package branch

import (
	"fmt"
	"strings"
)

// ArmText is the finding text of an arm under branch granularity.
func ArmText(a Arm) string {
	switch a.Label {
	case "true", "false", "error":
		return a.Label + " arm never taken"
	case "body":
		return "body never entered"
	case "exit":
		return "exit never taken"
	case "handler":
		return "handler never entered"
	case "default":
		return "default never matched"
	case "no match":
		return "case always matched"
	}
	if strings.HasPrefix(a.Label, "case ") {
		return a.Label + " never matched"
	}
	if strings.HasPrefix(a.Label, "operand ") {
		if a.Text != "" {
			return fmt.Sprintf("%s (%s) never evaluated", a.Label, a.Text)
		}
		return a.Label + " never evaluated"
	}
	return a.Label + " arm never taken"
}
