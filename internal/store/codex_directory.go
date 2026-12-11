package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type CodexWorkspace struct {
	Directory   string
	Home        string
	Frame       string
	HistoryRows int
}

// CodexWorkspace keys the last observation to a launch on a specific pane.
func (s *Store) CodexWorkspace(sess Session, socket string, pid int) (CodexWorkspace, error) {
	var workspace CodexWorkspace
	err := s.db.QueryRow(`SELECT codex_directory, codex_directory_home, codex_directory_frame, codex_directory_history_rows
		FROM sessions WHERE id = ? AND tool = 'codex'
		AND archived = 0 AND codex_directory_scope = ?`,
		sess.ID, codexDirectoryScope(sess, socket, pid)).
		Scan(&workspace.Directory, &workspace.Home, &workspace.Frame, &workspace.HistoryRows)
	if errors.Is(err, sql.ErrNoRows) {
		return CodexWorkspace{}, nil
	}
	return workspace, err
}

// RememberCodexWorkspace also records a checked frame with no directory.
func (s *Store) RememberCodexWorkspace(sess Session, socket string, pid int, workspace CodexWorkspace, observedAt time.Time) error {
	_, err := s.db.Exec(`UPDATE sessions SET codex_directory = ?, codex_directory_home = ?, codex_directory_frame = ?,
		codex_directory_history_rows = ?, codex_directory_scope = ?, codex_directory_observed_at = ?
		WHERE id = ? AND tool = 'codex' AND archived = 0
		AND (created_at = ? OR (created_at > 0 AND created_at < ? AND created_at = ?))
		AND (agent_launched_at = ? OR (agent_launched_at > 0 AND agent_launched_at < ? AND agent_launched_at = ?))
		AND (tmux_socket = '' OR tmux_socket = ?) AND codex_directory_observed_at < ?`,
		workspace.Directory, workspace.Home, workspace.Frame, workspace.HistoryRows,
		codexDirectoryScope(sess, socket, pid), encodeTime(observedAt),
		sess.ID, encodeTime(sess.CreatedAt), secondsCeiling, sess.CreatedAt.Unix(),
		LaunchStamp(sess.AgentLaunchedAt), secondsCeiling, sess.AgentLaunchedAt.Unix(),
		socket, encodeTime(observedAt))
	return err
}

func codexDirectoryScope(sess Session, socket string, pid int) string {
	return fmt.Sprintf("%d:%d:%s", encodeTime(sess.LaunchTime()), pid, socket)
}
