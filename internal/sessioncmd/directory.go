package sessioncmd

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"time"

	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/sysstat"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// LiveDirectory follows the workspace Codex displays even when its process
// keeps its launch directory and the new thread has yet to report a turn.
func LiveDirectory(ctx context.Context, st *store.Store, driver *tmux.Driver, engine *status.Engine, sess store.Session, pane tmux.Pane, agentAlive bool, screen string, capturedAt time.Time) string {
	if sess.Tool != "codex" || sess.Archived || pane.PID == 0 || !agentAlive {
		return pane.Path
	}
	socket := driver.SocketPath()
	saved, _ := st.CodexWorkspace(sess, socket, pane.PID)
	plain := engine.Plain(sess.Tool, screen)
	frame := fmt.Sprintf("%x", sha256.Sum256([]byte(plain)))
	if frame == saved.Frame && pane.HistoryRows == saved.HistoryRows {
		return directoryOrPane(saved.Directory, pane.Path)
	}
	cwd, home, observed := sessionreport.CodexDirectory(plain, saved.Directory, saved.Home)
	if !observed && pane.HistoryRows > 0 {
		capturedAt = time.Now()
		lines := tmux.AllHistory
		if saved.Frame != "" && pane.HistoryRows > saved.HistoryRows {
			// Look back to the previous viewport. An initial read or a
			// changed viewport on a full ring may need all retained rows.
			lines = pane.HistoryRows - saved.HistoryRows + pane.Height
		}
		history, err := driver.CapturePaneHistoryContext(ctx, sess.ID, lines)
		if err != nil {
			return directoryOrPane(saved.Directory, pane.Path)
		}
		cwd, home, observed = sessionreport.CodexDirectory(engine.Plain(sess.Tool, history), saved.Directory, saved.Home)
	}
	if !observed {
		cwd = saved.Directory
	}
	// A failed cache write doesn't stop the current frame from supplying its path.
	_ = st.RememberCodexWorkspace(sess, socket, pane.PID, store.CodexWorkspace{
		Directory: cwd, Home: home, Frame: frame, HistoryRows: pane.HistoryRows,
	}, capturedAt)
	return directoryOrPane(cwd, pane.Path)
}

func directoryOrPane(directory, panePath string) string {
	if directory != "" {
		if info, err := os.Stat(directory); err == nil && info.IsDir() {
			return directory
		}
	}
	return panePath
}

func (r *runtime) resolveDirectories(sessions []store.Session, panes map[string]tmux.Pane) {
	var pids []int
	var candidates []store.Session
	socket := r.driver.SocketPath()
	for _, sess := range sessions {
		pane := panes[sess.ID]
		if sess.Tool == "codex" && !sess.Archived && pane.PID > 0 && (sess.TmuxSocket == "" || sess.TmuxSocket == socket) {
			pids = append(pids, pane.PID)
			candidates = append(candidates, sess)
		}
	}
	if len(candidates) == 0 {
		return
	}
	trees := sysstat.Trees(pids)
	var ids []string
	for _, sess := range candidates {
		stat := trees[panes[sess.ID].PID]
		if stat.OK && stat.Procs > 1 {
			ids = append(ids, sess.ID)
		}
	}
	capturedAt := time.Now()
	screens := r.driver.CapturePanes(ids)
	plain := &status.Engine{}
	for _, sess := range candidates {
		screen, ok := screens[sess.ID]
		if !ok {
			continue
		}
		pane := panes[sess.ID]
		pane.Path = LiveDirectory(context.Background(), r.store, r.driver, plain, sess, pane, true, screen, capturedAt)
		panes[sess.ID] = pane
	}
}
