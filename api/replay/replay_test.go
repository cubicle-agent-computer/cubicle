package replay

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
)

// Review table: ExitCode is optional in the audit type; rendering must not panic.
func TestExecWithoutExitCode(t *testing.T) {
	var b bytes.Buffer
	err := Render(&b, []audit.Event{{Seq: 1, Type: "exec", Time: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), Command: "pytest"}}, "")
	if err != nil || !strings.Contains(b.String(), "exit ?") {
		t.Fatalf("%v\n%s", err, b.String())
	}
}
