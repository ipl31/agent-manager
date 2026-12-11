package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CodexDirectory keys the last observation to a launch on a specific pane.
// A revived session still has its original launch directory in Session.Cwd.
func (s *Store) CodexDirectory(sess Session, socket string, pid int) (string, error) {
	var directory string
	err := s.db.QueryRow(`SELECT codex_directory FROM sessions WHERE id = ? AND tool = 'codex'
		AND archived = 0 AND codex_directory_scope = ?`,
		sess.ID, codexDirectoryScope(sess, socket, pid)).Scan(&directory)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return directory, err
}

// RememberCodexDirectory also records an empty observation when a new
// screen supersedes the cached path without exposing a usable replacement.
func (s *Store) RememberCodexDirectory(sess Session, socket string, pid int, directory string, observedAt time.Time) error {
	_, err := s.db.Exec(`UPDATE sessions SET codex_directory = ?, codex_directory_scope = ?, codex_directory_observed_at = ?
		WHERE id = ? AND tool = 'codex' AND archived = 0
		AND (created_at = ? OR (created_at > 0 AND created_at < ? AND created_at = ?))
		AND (agent_launched_at = ? OR (agent_launched_at > 0 AND agent_launched_at < ? AND agent_launched_at = ?))
		AND (tmux_socket = '' OR tmux_socket = ?) AND codex_directory_observed_at < ?`,
		directory, codexDirectoryScope(sess, socket, pid), encodeTime(observedAt),
		sess.ID, encodeTime(sess.CreatedAt), secondsCeiling, sess.CreatedAt.Unix(),
		LaunchStamp(sess.AgentLaunchedAt), secondsCeiling, sess.AgentLaunchedAt.Unix(),
		socket, encodeTime(observedAt))
	return err
}

func codexDirectoryScope(sess Session, socket string, pid int) string {
	return fmt.Sprintf("%d:%d:%s", encodeTime(sess.LaunchTime()), pid, socket)
}
