package sessioncmd

import (
	"context"

	"github.com/YoanWai/agent-manager/internal/sessionreport"

	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/sysstat"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

const codexDirectoryHistory = 300

// LiveDirectory follows Codex's own workspace display. /cd and /worktree
// replace the thread before SessionStart or UserPromptSubmit can report it,
// while the foreground process keeps the directory tmux sees.
func LiveDirectory(ctx context.Context, driver *tmux.Driver, engine *status.Engine, sess store.Session, pane tmux.Pane, agentAlive bool, screen string) string {
	if sess.Tool != "codex" || sess.Archived || pane.PID == 0 || !agentAlive {
		return pane.Path
	}
	cwd, observed := sessionreport.CodexDirectory(engine.Plain(sess.Tool, screen))
	if !observed {
		history, _ := driver.CapturePaneHistoryContext(ctx, sess.ID, codexDirectoryHistory)
		cwd, _ = sessionreport.CodexDirectory(engine.Plain(sess.Tool, history))
	}
	if cwd != "" {
		return cwd
	}
	return pane.Path
}

func (r *runtime) resolveDirectories(sessions []store.Session, panes map[string]tmux.Pane) {
	var pids []int
	var ids []string
	socket := r.driver.SocketPath()
	for _, sess := range sessions {
		pane := panes[sess.ID]
		if sess.Tool == "codex" && !sess.Archived && pane.PID > 0 && (sess.TmuxSocket == "" || sess.TmuxSocket == socket) {
			pids = append(pids, pane.PID)
			ids = append(ids, sess.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	trees := sysstat.Trees(pids)
	live := ids[:0]
	for _, id := range ids {
		stat := trees[panes[id].PID]
		if stat.OK && stat.Procs > 1 {
			live = append(live, id)
		}
	}
	screens := r.driver.CapturePanesHistoryContext(context.Background(), live, codexDirectoryHistory)
	plain := &status.Engine{}
	for _, id := range live {
		pane := panes[id]
		if cwd, _ := sessionreport.CodexDirectory(plain.Plain("codex", screens[id])); cwd != "" {
			pane.Path = cwd
			panes[id] = pane
		}
	}
}
