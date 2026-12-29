package execution

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestLaunchNoteWaitsForPiTranscript(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", root)
	for _, autoNamed := range []bool{false, true} {
		name := "named"
		if autoNamed {
			name = "auto-named"
		}
		t.Run(name, func(t *testing.T) {
			m := buildModel(t)
			pi := builtinCLIs(t)["pi"]
			tool := m.poller.clis["ready-tool"]
			tool.LaunchWithFirstNote = pi.LaunchWithFirstNote
			tool.Transcript = pi.Transcript
			m.poller.clis["ready-tool"] = tool

			plan := launch.Assemble(pi, "", autoNamed, false)
			sess := launchReadyTool(t, m, plan.LaunchPrompt, time.Now().Add(-time.Minute))
			sess.AgentSessionID = plan.AgentSessionID
			sess.PendingInputs = plan.PendingInputs
			testenv.Must(t, m.store.Delete(sess.ID))
			testenv.Must(t, m.store.CreateSession(sess))
			queueMessage(t, m, sess.ID, "follow-up after startup")
			settledPane(t, m, sess.ID, "❯")

			m.applyCmd(t, m.refreshCmd())
			current, err := m.store.Get(sess.ID)
			testenv.Must(t, err)
			queued, err := m.store.QueuedCount(sess.ID)
			testenv.Must(t, err)
			if current.Status != status.Starting || queued != 1 ||
				!slices.Equal(current.PendingInputs, plan.PendingInputs) || current.PendingInputClaimed {
				t.Fatalf("before pickup: status=%s, queued=%d, pending=%q, claimed=%v",
					current.Status, queued, current.PendingInputs, current.PendingInputClaimed)
			}

			cwd, err := filepath.EvalSymlinks(sess.Cwd)
			testenv.Must(t, err)
			path := filepath.Join(root, piSessionDir(cwd), "2026-10-11T13-29-11-397Z_"+sess.AgentSessionID+".jsonl")
			note, err := json.Marshal(plan.LaunchPrompt)
			testenv.Must(t, err)
			testenv.WriteFile(t, path, `{"type":"message","message":{"role":"user","content":`+string(note)+`}}`+"\n", time.Now())
			if tail := m.poller.readTranscriptTail(sess, cwd); !tail.launchNoteSeen || tail.prompt != "" {
				t.Fatalf("transcript pickup = %v, visible prompt = %q", tail.launchNoteSeen, tail.prompt)
			}

			m.applyCmd(t, m.refreshCmd())
			current, err = m.store.Get(sess.ID)
			testenv.Must(t, err)
			queued, err = m.store.QueuedCount(sess.ID)
			testenv.Must(t, err)
			if current.LaunchPrompt != "" || len(current.PendingInputs) != 0 || queued != len(plan.PendingInputs) {
				t.Fatalf("after pickup: launch=%q, pending=%q, queued=%d", current.LaunchPrompt, current.PendingInputs, queued)
			}
		})
	}
}
