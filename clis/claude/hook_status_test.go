package claude

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestHookStatusPermissionOutlastsConcurrentNotice(t *testing.T) {
	const childEnv = "AM_TEST_PERMISSION_HOOK"
	if os.Getenv(childEnv) != "" {
		if _, err := os.Stdout.WriteString("ready\n"); err != nil {
			t.Fatal(err)
		}
		testenv.Must(t, HookStatus([]string{"permission"}, strings.NewReader(`{"agent_id":"a1"}`)))
		return
	}

	path := filepath.Join(t.TempDir(), "concurrent session.status")
	t.Setenv(hooks.EnvStatusFile, path)
	testenv.Must(t, HookStatus([]string{"working"}, strings.NewReader("")))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHookStatusPermissionOutlastsConcurrentNotice$")
	cmd.Env = append(os.Environ(), childEnv+"=1", "GORACE=atexit_sleep_ms=0")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	testenv.Must(t, err)

	done := make(chan error, 1)
	err = hooks.WithStatusFile(path, func(file hooks.StatusFile) error {
		// Pause a notification after it sees working, before its waiting write.
		waiting, _, err := waitingOwner(file)
		testenv.Must(t, err)
		if waiting {
			t.Fatal("initial status is already waiting")
		}
		testenv.Must(t, cmd.Start())
		line, err := bufio.NewReader(stdout).ReadString('\n')
		go func() { done <- cmd.Wait() }()
		testenv.Must(t, err)
		if line != "ready\n" {
			t.Fatalf("permission hook did not start: %q", line)
		}
		select {
		case err := <-done:
			t.Fatalf("permission hook finished before the notice wrote: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		return file.Write("waiting")
	})
	testenv.Must(t, err)
	testenv.Must(t, <-done)
	raw, err := os.ReadFile(path)
	testenv.Must(t, err)
	if string(raw) != "waiting a1" {
		t.Fatalf("status after overlapping hooks = %q, want waiting a1", raw)
	}
	testenv.Must(t, HookStatus([]string{"tool"}, strings.NewReader(`{"agent_id":"a1"}`)))
	raw, err = os.ReadFile(path)
	testenv.Must(t, err)
	if string(raw) != "working" {
		t.Fatalf("status after owner's tool event = %q, want working", raw)
	}
}
