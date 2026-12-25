package store

import "encoding/json"

// CaptureContext describes the conversation store and lookup paths for a
// specific launch. The environment contains only variables used to locate
// the CLI and its store.
type CaptureContext struct {
	Store       string
	LaunchStamp int64
	Cwd         string
	Path        string
	Env         map[string]string
	Unavailable bool `json:",omitempty"`
}

// SetRelaunchCapture stores the context and its snapshot together before the
// pane starts, so a poll can never compare a snapshot against another store.
func (s *Store) SetRelaunchCapture(id string, capture *CaptureContext, snapshot map[string]int64, takeSnapshot bool) error {
	contextJSON, err := json.Marshal(capture)
	if err != nil {
		return err
	}
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE sessions SET capture_context = ?,
		relaunch_snapshot = CASE WHEN ? THEN ? ELSE relaunch_snapshot END WHERE id = ?`,
		string(contextJSON), takeSnapshot, string(snapshotJSON), id)
	if err != nil {
		return err
	}
	return requireRow(res, id)
}
