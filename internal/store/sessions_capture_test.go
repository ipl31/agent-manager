package store

import (
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestBindAgentSessionIDRejectsAReplacedCaptureContext(t *testing.T) {
	st := newTestStore(t)
	first := &CaptureContext{Store: "cursor", Path: "first"}
	testenv.Must(t, st.CreateSession(Session{ID: "sess", Name: "sess", Tool: "cursor", CaptureContext: first}))
	now := time.Now()
	next := &CaptureContext{Store: "cursor", Path: "next", LaunchStamp: LaunchStamp(now)}
	testenv.Must(t, st.SetRelaunchCapture("sess", next, map[string]int64{"picked": 1}, true))
	if bound, err := st.BindAgentSessionID("sess", "cursor", "stale", time.Time{}, first); err != nil || bound {
		t.Fatalf("old context bind = %t, %v", bound, err)
	}
	testenv.Must(t, st.SetAgentLaunchedAt("sess", now))
	if bound, err := st.BindAgentSessionID("sess", "cursor", "picked", now, next); err != nil || !bound {
		t.Fatalf("new context bind = %t, %v", bound, err)
	}
}
