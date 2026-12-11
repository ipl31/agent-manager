package store

import (
	"testing"
	"time"
)

func TestCodexDirectoryBelongsToTheLatestObservationOfItsLaunch(t *testing.T) {
	st := newTestStore(t)
	now := time.Now()
	sess := Session{ID: "codex", Tool: "codex", TmuxSocket: "own-socket", CreatedAt: now}
	if err := st.CreateSession(sess); err != nil {
		t.Fatal(err)
	}
	remember := func(sess Session, dir string, when time.Time) {
		t.Helper()
		if err := st.RememberCodexWorkspace(sess, "own-socket", 12, CodexWorkspace{Directory: dir}, when); err != nil {
			t.Fatal(err)
		}
	}
	assertDirectory := func(sess Session, socket string, pid int, want string) {
		t.Helper()
		if got, err := st.CodexWorkspace(sess, socket, pid); err != nil || got.Directory != want {
			t.Fatalf("remembered directory = %q, %v, want %q", got.Directory, err, want)
		}
	}
	remember(sess, "/new", now.Add(time.Second))
	remember(sess, "/old", now)
	assertDirectory(sess, "own-socket", 12, "/new")
	assertDirectory(sess, "own-socket", 13, "")
	assertDirectory(sess, "other-socket", 12, "")
	remember(sess, "", now.Add(2*time.Second))
	remember(sess, "/old", now)
	assertDirectory(sess, "own-socket", 12, "")

	launchedAt := now.Add(3 * time.Second)
	remember(sess, "/previous-launch", now.Add(time.Minute))
	if err := st.RestartAgent(sess.ID, "", launchedAt); err != nil {
		t.Fatal(err)
	}
	prior := sess
	sess.AgentLaunchedAt = launchedAt
	assertDirectory(sess, "own-socket", 12, "")
	remember(sess, "/relaunched", launchedAt)
	remember(prior, "/stale", now.Add(time.Hour))
	assertDirectory(sess, "own-socket", 12, "/relaunched")
}
