package sessioncmd

import (
	"context"
	"os"
	"time"

	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/sysstat"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// LiveDirectory follows Codex's own workspace display. /cd and /worktree
// replace the thread before SessionStart or UserPromptSubmit can report it,
// while the foreground process keeps the directory tmux sees.
func LiveDirectory(ctx context.Context, st *store.Store, driver *tmux.Driver, engine *status.Engine, sess store.Session, pane tmux.Pane, agentAlive bool, screen string, capturedAt time.Time) string {
	if sess.Tool != "codex" || sess.Archived || pane.PID == 0 || !agentAlive {
		return pane.Path
	}
	cwd, observed := sessionreport.CodexDirectory(engine.Plain(sess.Tool, screen))
	if !observed {
		capturedAt = time.Now()
		history, _ := driver.CapturePaneHistoryContext(ctx, sess.ID, tmux.AllHistory)
		cwd, observed = sessionreport.CodexDirectory(engine.Plain(sess.Tool, history))
	}
	return directoryFromObservation(st, sess, pane, driver.SocketPath(), cwd, observed, capturedAt)
}

func directoryFromObservation(st *store.Store, sess store.Session, pane tmux.Pane, socket, cwd string, observed bool, capturedAt time.Time) string {
	if observed {
		// Persistence is a fallback for later readers. The current pane
		// still supplies its directory if the store is temporarily unavailable.
		_ = st.RememberCodexDirectory(sess, socket, pane.PID, cwd, capturedAt)
		if cwd != "" {
			return cwd
		}
	} else if previous, err := st.CodexDirectory(sess, socket, pane.PID); err == nil && previous != "" {
		if info, err := os.Stat(previous); err == nil && info.IsDir() {
			return previous
		}
	}
	return pane.Path
}

func (r *runtime) resolveDirectories(sessions []store.Session, panes map[string]tmux.Pane) {
	var pids []int
	var ids []string
	codexSessions := make(map[string]store.Session)
	socket := r.driver.SocketPath()
	for _, sess := range sessions {
		pane := panes[sess.ID]
		if sess.Tool == "codex" && !sess.Archived && pane.PID > 0 && (sess.TmuxSocket == "" || sess.TmuxSocket == socket) {
			pids = append(pids, pane.PID)
			ids = append(ids, sess.ID)
			codexSessions[sess.ID] = sess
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
	capturedAt := time.Now()
	screens := r.driver.CapturePanesHistoryContext(context.Background(), live, tmux.AllHistory)
	plain := &status.Engine{}
	for _, id := range live {
		pane := panes[id]
		cwd, observed := sessionreport.CodexDirectory(plain.Plain("codex", screens[id]))
		pane.Path = directoryFromObservation(r.store, codexSessions[id], pane, socket, cwd, observed, capturedAt)
		panes[id] = pane
	}
}
