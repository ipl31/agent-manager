package execution

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/keepawake"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

type recordedAwake struct {
	closed bool
}

func (r *recordedAwake) Update(_ context.Context, activity keepawake.Activity) keepawake.State {
	return keepawake.State{Activity: activity, Active: activity != (keepawake.Activity{})}
}

func (r *recordedAwake) Close() { r.closed = true }

func TestWorkInFlightAcrossWorkspace(t *testing.T) {
	sessions := []store.Session{
		{ID: "a", Status: status.Working, TmuxSocket: "ours"},
		{ID: "b", Status: status.Working, TmuxSocket: "ours"},
		{ID: "c", Status: status.Waiting, TmuxSocket: "ours"},
		{ID: "launch", PendingInputs: []string{"input"}, TmuxSocket: "ours"},
		{ID: "other", Status: status.Working, TmuxSocket: "theirs"},
		{ID: "archived", Status: status.Working, Archived: true},
		{ID: "stale", Status: status.Working, TmuxSocket: "ours"},
		{ID: "legacy"},
	}
	panes := map[string]tmux.Pane{"a": {PID: 1}, "b": {PID: 2}, "c": {PID: 3}, "launch": {PID: 4}}
	queued := map[string]int{"c": 2, "other": 1, "archived": 1, "legacy": 1}
	if got := workInFlight(sessions, panes, queued, nil, "ours", true); got != (keepawake.Activity{Working: 2, Queued: 4}) {
		t.Fatalf("workspace activity = %+v", got)
	}
	sessions[0].Status, sessions[1].Status = status.Finished, status.Idle
	if got := workInFlight(sessions, panes, queued, nil, "ours", false); got != (keepawake.Activity{Queued: 3}) {
		t.Fatalf("queued-only activity = %+v", got)
	}
	sessions[3].PendingInputs = nil
	if got := workInFlight(sessions, panes, nil, map[string]bool{"launch": true}, "ours", false); got != (keepawake.Activity{Working: 1}) {
		t.Fatalf("launch handoff activity = %+v", got)
	}
	if got := workInFlight(sessions, panes, nil, nil, "ours", false); got != (keepawake.Activity{}) {
		t.Fatalf("resting workspace activity = %+v", got)
	}
}

func TestPollerKeepAwakeFollowsStoredSettingAndCloses(t *testing.T) {
	p, _ := newTestPollerWithSession(t)
	host := &recordedAwake{}
	p.keepAwake, p.interval, p.poke = host, time.Hour, make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	steps := make(chan Result, 1)
	results := p.run(ctx, p.awakeStep(ctx, func(ctx context.Context) Result {
		select {
		case result := <-steps:
			return result
		case <-ctx.Done():
			return Result{}
		}
	}))
	defer func() {
		cancel()
		for range results {
		}
		if !host.closed {
			t.Error("poller exited without releasing the inhibitor")
		}
	}()
	poll := func(result Result) Result {
		t.Helper()
		steps <- result
		p.RequestRefresh()
		select {
		case result := <-results:
			return result
		case <-time.After(5 * time.Second):
			t.Fatal("poller did not publish its result")
			return Result{}
		}
	}
	working := Result{Snapshot: Snapshot{workInFlight: keepawake.Activity{Working: 1}}}
	if got := poll(working); got.Snapshot.KeepAwake == nil || !got.Snapshot.KeepAwake.Active {
		t.Fatalf("missing setting should default on: %+v", got.Snapshot.KeepAwake)
	}
	testenv.Must(t, p.store.SetSetting(keepAwakeSetting, "off"))
	failed := errors.New("poll could not refresh")
	if got := poll(Result{Err: failed}); !errors.Is(got.Err, failed) || got.Snapshot.KeepAwake.Active {
		t.Fatalf("disabling during a failed poll should release: %+v", got)
	}
	testenv.Must(t, p.store.SetSetting(keepAwakeSetting, "on"))
	if got := poll(working); !got.Snapshot.KeepAwake.Active {
		t.Fatalf("enable did not take effect: %+v", got.Snapshot.KeepAwake)
	}
}
