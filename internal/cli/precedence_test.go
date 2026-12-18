package cli

import (
	"fmt"
	"strings"
	"testing"
)

// Flag over context over default, through the real command: --dry-run previews even
// where the context runs, --apply (or --yes) runs even where the context is pinned
// to preview, both together preview, and with no flag the context decides (unset runs).
func TestPrecedenceFlagContextDefault(t *testing.T) {
	for _, c := range []struct {
		mode  string
		flags []string
		want  int // changing requests sent
	}{
		{"", nil, 1}, {"apply", nil, 1}, {"dry-run", nil, 0},
		{"", []string{"--dry-run"}, 0}, {"apply", []string{"--dry-run"}, 0}, {"dry-run", []string{"--dry-run"}, 0},
		{"", []string{"--apply"}, 1}, {"dry-run", []string{"--apply"}, 1}, {"dry-run", []string{"--yes"}, 1}, {"dry-run", []string{"-y"}, 1},
		{"", []string{"--apply", "--dry-run"}, 0}, {"dry-run", []string{"--apply", "--dry-run"}, 0},
	} {
		t.Run(fmt.Sprintf("mode=%q flags=%v", c.mode, c.flags), func(t *testing.T) {
			srv, env := lab(t, "awx", "write")
			env = with(env, "AWXCTL_MODE", c.mode)
			_, errOut, code := runCLI(t, env, append([]string{"disable", "hosts", "web1"}, c.flags...)...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errOut)
			}
			if got := len(changing(srv)); got != c.want {
				t.Fatalf("sent %d changing requests, want %d: %s", got, c.want, errOut)
			}
			if c.want == 0 && !strings.Contains(errOut, "dry run: nothing was changed") {
				t.Errorf("a preview must say so: %s", errOut)
			}
		})
	}
}

// The tier still decides: a readonly context refuses a change that would run, and --dry-run still previews.
func TestReadonlyRefusesAChangeAndStillPreviews(t *testing.T) {
	srv, env := lab(t, "awx", "readonly")
	if _, errOut, code := runCLI(t, env, "disable", "hosts", "web1"); code != 8 || !strings.Contains(errOut, "--dry-run") || len(changing(srv)) != 0 {
		t.Fatalf("readonly default: exit %d, %d changes: %s", code, len(changing(srv)), errOut)
	}
	if _, errOut, code := runCLI(t, env, "disable", "hosts", "web1", "--dry-run"); code != 0 || len(changing(srv)) != 0 {
		t.Fatalf("readonly --dry-run: exit %d: %s", code, errOut)
	}
}

// A process started by the MCP server never runs a change unless it is given --apply.
func TestMCPChildNeverAppliesByDefault(t *testing.T) {
	for _, mode := range []string{"", "apply"} {
		srv, env := lab(t, "awx", "write")
		env = with(env, "AWXCTL_FROM_MCP", "1", "AWXCTL_MCP_WRITES", "1", "AWXCTL_MODE", mode)
		if _, errOut, code := runCLI(t, env, "disable", "hosts", "web1"); code != 0 || len(changing(srv)) != 0 {
			t.Errorf("mode %q: exit %d, %d changes: %s", mode, code, len(changing(srv)), errOut)
		}
	}
}
