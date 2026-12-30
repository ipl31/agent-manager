package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestHookStatusTransitions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "managed session.status")
	t.Setenv(hooks.EnvStatusFile, path)
	for _, step := range []struct{ name, action, input, want string }{
		{"start", "idle", "", "idle"},
		{"submit", "submitted", "", "submitted"},
		{"tool starts", "tool", "{}", "working"},
		{"foreground permission", "permission", `{"tool_input":{"agent_id":"nested"}}`, "waiting"},
		{"background tool preserves foreground permission", "tool", `{"agent_id":"a1"}`, "waiting"},
		{"foreground tool resumes", "tool", "{}", "working"},
		{"background permission", "permission", `{"agent_id":"a1"}`, "waiting a1"},
		{"notice preserves owner", "notice", "", "waiting a1"},
		{"other agent preserves owner", "tool", `{"agent_id":"a2"}`, "waiting a1"},
		{"owner resumes", "tool", `{"agent_id":"a1"}`, "working"},
		{"notice alone", "notice", "", "waiting"},
		{"stop", "finished", "", "finished"},
		{"failed stop", "errored", "", "errored"},
	} {
		t.Run(step.name, func(t *testing.T) {
			testenv.Must(t, HookStatus([]string{step.action}, strings.NewReader(step.input)))
			raw, err := os.ReadFile(path)
			testenv.Must(t, err)
			if string(raw) != step.want {
				t.Fatalf("status = %q, want %q", raw, step.want)
			}
		})
	}
	for range 2 {
		testenv.Must(t, HookStatus([]string{"end"}, strings.NewReader("")))
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("status after SessionEnd: %v, want absent", err)
		}
	}
}

func TestHookStatusRejectsInvalidInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.status")
	t.Setenv(hooks.EnvStatusFile, path)
	for _, args := range [][]string{nil, {"idle", "extra"}, {"unknown"}, {"tool"}, {"permission"}} {
		if err := HookStatus(args, strings.NewReader("{")); err == nil {
			t.Errorf("invalid hook call %q succeeded", args)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("status after invalid invocation: %v, want absent", err)
	}
	t.Setenv(hooks.EnvStatusFile, "")
	if err := HookStatus([]string{"idle"}, strings.NewReader("")); err == nil {
		t.Fatal("hook with missing status path succeeded")
	}
}
