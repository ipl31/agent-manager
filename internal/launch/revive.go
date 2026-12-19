package launch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

const ClaudeReviveFlagCommand = "claude-revive-flag"

func claudeReviveProbe(sess store.Session, tool config.Tool) bool {
	return sess.AgentSessionID != "" && tool.SessionReport == sessionreport.StyleClaude && tool.SessionIDFlag != ""
}

// ReviveEnvironment resolves Claude's flag inside the pane, after its launch
// profile is applied. The caller, tmux server, and an existing pane can each
// have a different Claude configuration.
func ReviveEnvironment(manager *hooks.Manager, sess store.Session, tool config.Tool, at time.Time, profile map[string]string) (string, map[string]string, string, error) {
	id := sess.AgentSessionID
	if !claudeReviveProbe(sess, tool) {
		return Environment(manager, sess.Tool, tool, ReviveCommand(tool, id), sess.ID, sess.Cwd, at, profile)
	}
	probe := tmux.ShellInvoke(Executable()) + " " + ClaudeReviveFlagCommand + " " + tmux.ShellQuote(id) + " " + tmux.ShellQuote(tool.SessionIDFlag)
	base := tool.Command + " " + claudeReviveFlagArg + " " + tmux.ShellQuote(id)
	return environment(manager, sess.Tool, tool, base, sess.ID, sess.Cwd, at, profile, claudeRevivePrelude(probe), manager.ReviveExitFile(sess.ID))
}

func ClaudeReviveFlag(out, diagnostics io.Writer, args []string) error {
	if len(args) != 2 || !agentsession.ValidSessionID(args[0]) {
		return fmt.Errorf("usage: %s <conversation-id> <new-session-flag>", ClaudeReviveFlagCommand)
	}
	cwd, lookupErr := os.Getwd()
	var saved bool
	if lookupErr == nil {
		saved, lookupErr = agentsession.ClaudeConversationSaved(cwd, args[0])
	}
	if lookupErr != nil {
		fmt.Fprintf(diagnostics, "agent-manager: cannot check conversation %s, trying Claude's resume: %v\n", args[0], lookupErr)
	}
	flag := args[1]
	if saved || lookupErr != nil {
		flag = config.ClaudeResumeFlag
	}
	_, err := fmt.Fprintln(out, flag)
	return err
}

var ErrClaudeReviveExit = errors.New("revive failed")

// WaitForRevive watches the startup hook and the pane launcher's exit code.
// A Claude dialog can block startup until the user answers it. After the
// wait, the poller still reads the same exit record if the pane goes quiet.
func WaitForRevive(manager *hooks.Manager, sess store.Session, tool config.Tool) error {
	if !claudeReviveProbe(sess, tool) {
		return nil
	}
	stamp := store.LaunchStamp(sess.AgentLaunchedAt)
	deadline := time.Now().Add(tmux.CommandTimeout)
	for {
		if exit, ok := manager.ReviveExit(sess.ID, stamp); ok {
			if exit != 0 {
				return fmt.Errorf("%w for %s (Claude exited with status %d)", ErrClaudeReviveExit, sess.Name, exit)
			}
			return nil
		}
		if _, started := manager.Read(sess.ID); started || time.Now().After(deadline) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}
