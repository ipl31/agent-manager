package sessioncmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/mcpreg"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

var claudeTestPane = PaneSize{Width: 150, Height: 24}

func spawnClaudeForRevive(t *testing.T, h *sessionHarness, runtime Runtime) (*Lifecycle, store.Session) {
	t.Helper()
	tool := config.Tool{
		Command:           "printf 'CLAUDE-LAUNCH %s %s\\n'",
		SessionIDFlag:     "--session-id",
		ResumeByIDCommand: "printf 'CLAUDE-RESUME %s\\n' {id}",
		SessionReport:     sessionreport.StyleClaude,
		MCP:               mcpreg.StyleNone,
	}
	runtime.Config.Tools["claude"] = tool
	lifecycle, err := NewLifecycle(runtime)
	testenv.Must(t, err)
	profileDir := t.TempDir()
	_, err = h.store.SetEnvVars("claude-test", map[string]string{"CLAUDE_CONFIG_DIR": profileDir})
	testenv.Must(t, err)
	plan := launch.Assemble("claude", tool, "", false, false)
	result, err := lifecycle.Spawn(SpawnRequest{
		Session: store.Session{
			ID: "clauderevive", Name: "claude-revive", Tool: "claude", Cwd: t.TempDir(), Environment: "claude-test",
		},
		Tool: tool,
		Plan: plan,
		Pane: claudeTestPane,
	})
	testenv.Must(t, err)
	waitForPaneText(t, h.driver, result.Session.ID, "CLAUDE-LAUNCH --session-id "+plan.AgentSessionID)
	return lifecycle, result.Session
}

func writeClaudeReviveTranscript(t *testing.T, h *sessionHarness, sess store.Session, id string) {
	t.Helper()
	profile, err := h.store.LaunchEnv(sess.Environment)
	testenv.Must(t, err)
	t.Setenv("CLAUDE_CONFIG_DIR", profile["CLAUDE_CONFIG_DIR"])
	path, err := agentsession.ClaudeTranscriptPath(sess.Cwd, id)
	testenv.Must(t, err)
	testenv.Must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	testenv.Must(t, os.WriteFile(path, []byte("{\"type\":\"user\",\"message\":{\"content\":\"saved turn\"}}\n"), 0o600))
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
}
