package launch

import (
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

// ReviveEnvironment resolves Claude's flag inside the pane, after its launch
// profile is applied. The caller, tmux server, and an existing pane can each
// have a different Claude configuration.
func ReviveEnvironment(manager *hooks.Manager, sess store.Session, tool config.Tool, at time.Time, profile map[string]string) (string, map[string]string, string, error) {
	id := sess.AgentSessionID
	if id == "" || tool.SessionReport != sessionreport.StyleClaude || tool.SessionIDFlag == "" {
		return Environment(manager, sess.Tool, tool, ReviveCommand(tool, id), sess.ID, sess.Cwd, at, profile)
	}
	probe := tmux.ShellInvoke(Executable()) + " " + ClaudeReviveFlagCommand + " " + tmux.ShellQuote(id) + " " + tmux.ShellQuote(tool.SessionIDFlag)
	base := tool.Command + " " + claudeReviveFlagArg + " " + tmux.ShellQuote(id)
	return environment(manager, sess.Tool, tool, base, sess.ID, sess.Cwd, at, profile, claudeRevivePrelude(probe))
}

func ClaudeReviveFlag(out io.Writer, args []string) error {
	if len(args) != 2 || !agentsession.ValidSessionID(args[0]) {
		return fmt.Errorf("usage: %s <conversation-id> <new-session-flag>", ClaudeReviveFlagCommand)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	saved, err := agentsession.ClaudeConversationSaved(cwd, args[0])
	if err != nil {
		return fmt.Errorf("cannot check conversation %s: %w", args[0], err)
	}
	flag := args[1]
	if saved {
		flag = config.ClaudeResumeFlag
	}
	_, err = fmt.Fprintln(out, flag)
	return err
}
