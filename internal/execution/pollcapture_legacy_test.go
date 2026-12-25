package execution

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

func TestCaptureRecoversAProfileFromAVerifiedLegacyLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows launches did not record the agent PID")
	}
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	testenv.Must(t, err)
	t.Cleanup(func() { st.Close() })
	manager := hooks.NewManager(dir)
	cwd, home := t.TempDir(), t.TempDir()
	now := time.Now()
	const id = "legacy"
	sess := store.Session{ID: id, Name: id, Tool: "cursor", Cwd: cwd, Environment: "work", CreatedAt: now}
	testenv.Must(t, st.CreateSession(sess))
	_, err = st.SetEnvVars("work", map[string]string{"NO_COLOR": "1"})
	testenv.Must(t, err)
	chat := "11111111-1111-4111-8111-111111111111"
	writeCursorCaptureMeta(t, filepath.Join(home, ".cursor"), cwd, chat, now)
	cmd := exec.Command("sleep", "30")
	cmd.Dir = cwd
	cmd.Env = []string{"HOME=" + home, "NO_COLOR=1", hooks.EnvSessionID + "=" + id, hooks.EnvLaunch + "=0"}
	testenv.Must(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	testenv.Must(t, os.MkdirAll(manager.Dir(), 0o700))
	testenv.Must(t, os.WriteFile(manager.AgentFile(id), fmt.Appendf(nil, "%d 0 test-tty\n", cmd.Process.Pid), 0o600))
	runner := New(Dependencies{Store: st, Hooks: manager}, Options{SessionTools: map[string]config.Tool{"cursor": {SessionStore: "cursor"}}})
	panes := map[string]tmux.Pane{id: {PID: cmd.Process.Pid, TTY: "test-tty"}}
	n, err := runner.captureAgentSessionIDs([]store.Session{sess}, panes, runner.holdGeneration())
	if err != nil || n != 1 {
		t.Fatalf("legacy capture = %d, %v", n, err)
	}
	got, err := st.Get(id)
	testenv.Must(t, err)
	if got.AgentSessionID != chat {
		t.Fatalf("legacy capture bound %q, want %q", got.AgentSessionID, chat)
	}
}
