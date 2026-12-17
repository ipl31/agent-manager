package execution

import (
	"context"

	"github.com/YoanWai/agent-manager/internal/keepawake"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

const keepAwakeSetting = "keep_awake"

type awakeController interface {
	Update(context.Context, keepawake.Activity) keepawake.State
	Close()
}

func (p *Runner) awakeStep(ctx context.Context, step func(context.Context) Result) func() Result {
	var activity keepawake.Activity
	enabled := true
	return func() Result {
		result := step(ctx)
		if ctx.Err() != nil {
			return result
		}
		if result.Err == nil {
			activity = result.Snapshot.workInFlight
		}
		if value, err := p.store.Setting(keepAwakeSetting); err == nil {
			enabled = value != "off"
		}
		want := activity
		if !enabled {
			want = keepawake.Activity{}
		}
		state := p.keepAwake.Update(ctx, want)
		result.Snapshot.KeepAwake = &state
		return result
	}
}

func workInFlight(sessions []store.Session, panes map[string]tmux.Pane, queued map[string]int, launchSent map[string]bool, pendingLaunchInputs int, socket string, leading bool) keepawake.Activity {
	activity := keepawake.Activity{Queued: pendingLaunchInputs}
	for _, sess := range sessions {
		live := panes[sess.ID].PID > 0
		if sess.Archived || (sess.TmuxSocket != socket && (sess.TmuxSocket != "" || (!live && !leading))) {
			continue
		}
		activity.Queued += queued[sess.ID]
		if !live {
			continue
		}
		if sess.Status == status.Working || launchSent[sess.ID] {
			activity.Working++
		}
	}
	return activity
}
