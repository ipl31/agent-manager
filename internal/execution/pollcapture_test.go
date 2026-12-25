package execution

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

func TestCaptureAgentSessionIDsUsesProfileStore(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(dbPath)
	testenv.Must(t, err)
	t.Cleanup(func() { st.Close() })
	manager, profile, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", manager)
	_, err = st.SetEnvVars("work", map[string]string{"CODEX_HOME": profile})
	testenv.Must(t, err)
	now := time.Now()
	for id, home := range map[string]string{"manager-id": manager, "profile-id": profile} {
		writeCodexRollout(t, filepath.Join(home, "sessions", "rollout-"+id+".jsonl"), id, cwd, now)
	}
	for _, tc := range []struct {
		name     string
		snapshot map[string]int64
		passes   int
	}{
		{name: "capture", passes: 1},
		{name: "picker recapture", snapshot: map[string]int64{"profile-id": now.Add(-time.Minute).UnixNano()}, passes: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := st.SetEnvVars("work", map[string]string{"CODEX_HOME": profile})
			testenv.Must(t, err)
			env, err := st.LaunchEnv("work")
			testenv.Must(t, err)
			launch := agentsession.Launch{Cwd: cwd, Env: env}
			sess := store.Session{ID: "profiled", Name: "profiled", Tool: "codex", Cwd: cwd, Environment: "work", CreatedAt: now, CaptureContext: launch.CaptureContext("codex")}
			testenv.Must(t, st.CreateSession(sess))
			t.Cleanup(func() { testenv.Must(t, st.Delete(sess.ID)) })
			if tc.snapshot != nil {
				testenv.Must(t, st.SetRelaunchSnapshot(sess.ID, tc.snapshot))
			}
			_, err = st.SetEnvVars("work", map[string]string{"CODEX_HOME": manager})
			testenv.Must(t, err)
			// The polling process may have restarted after the profile edit.
			opened, err := store.Open(dbPath)
			testenv.Must(t, err)
			t.Cleanup(func() { opened.Close() })
			runner := New(Dependencies{Store: opened}, Options{})
			sess, err = opened.Get(sess.ID)
			testenv.Must(t, err)
			panes := map[string]tmux.Pane{sess.ID: {PID: 123}}
			for pass := 1; pass <= tc.passes; pass++ {
				captured, err := runner.captureAgentSessionIDs([]store.Session{sess}, panes, runner.holdGeneration())
				testenv.Must(t, err)
				if (captured == 1) != (pass == tc.passes) {
					t.Fatalf("pass %d of %d captured %d", pass, tc.passes, captured)
				}
			}
			got, err := st.Get(sess.ID)
			testenv.Must(t, err)
			if got.AgentSessionID != "profile-id" {
				t.Fatalf("captured %q, want profile-id", got.AgentSessionID)
			}
		})
	}
}

func TestPickerRecaptureScopesCursorByStore(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "distinct stores"
		if shared {
			name = "shared store"
		}
		t.Run(name, func(t *testing.T) {
			st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
			testenv.Must(t, err)
			t.Cleanup(func() { st.Close() })
			cwd := t.TempDir()
			rootA, rootB := t.TempDir(), t.TempDir()
			if shared {
				rootB = rootA + string(filepath.Separator) + "."
			}
			now := time.Now()
			var sessions []store.Session
			panes := map[string]tmux.Pane{}
			for _, tc := range []struct{ id, root, chat string }{
				{"a", rootA, "11111111-1111-4111-8111-111111111111"},
				{"b", rootB, "22222222-2222-4222-8222-222222222222"},
			} {
				launch := agentsession.Launch{Cwd: cwd, Env: agentsession.Env{"CURSOR_CONFIG_DIR": tc.root}}
				capture := launch.CaptureContext("cursor")
				sess := store.Session{ID: tc.id, Name: tc.id, Tool: "cursor", Cwd: cwd, Environment: tc.id, CreatedAt: now, CaptureContext: capture}
				testenv.Must(t, st.CreateSession(sess))
				// Only one conversation moves relative to each snapshot,
				// even in the shared-store case.
				other := "11111111-1111-4111-8111-111111111111"
				if tc.chat == other {
					other = "22222222-2222-4222-8222-222222222222"
				}
				testenv.Must(t, st.SetRelaunchSnapshot(tc.id, map[string]int64{other: now.Truncate(time.Millisecond).UnixNano()}))
				sess, err = st.Get(tc.id)
				testenv.Must(t, err)
				sessions = append(sessions, sess)
				panes[tc.id] = tmux.Pane{PID: 123}
				writeCursorCaptureMeta(t, tc.root, cwd, tc.chat, now)
			}
			runner := New(Dependencies{Store: st}, Options{})
			n, err := runner.captureAgentSessionIDs(sessions, panes, runner.holdGeneration())
			testenv.Must(t, err)
			if n != 0 {
				t.Fatalf("first sighting captured %d", n)
			}
			n, err = runner.captureAgentSessionIDs(sessions, panes, runner.holdGeneration())
			testenv.Must(t, err)
			want := 2
			if shared {
				want = 0
			}
			if n != want {
				t.Fatalf("second sighting captured %d, want %d", n, want)
			}
		})
	}
}

func writeCursorCaptureMeta(t *testing.T, root, cwd, chat string, now time.Time) {
	t.Helper()
	bucket := fmt.Sprintf("%x", md5.Sum([]byte(cwd)))
	dir := filepath.Join(root, "chats", bucket, chat)
	testenv.Must(t, os.MkdirAll(dir, 0o755))
	meta, err := json.Marshal(map[string]any{"cwd": cwd, "createdAtMs": now.UnixMilli(), "updatedAtMs": now.UnixMilli()})
	testenv.Must(t, err)
	testenv.Must(t, os.WriteFile(filepath.Join(dir, "meta.json"), meta, 0o600))
}
