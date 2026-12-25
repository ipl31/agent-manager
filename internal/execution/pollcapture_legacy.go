package execution

import (
	"strconv"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/conversation"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/shirou/gopsutil/v4/process"
)

// A migrated row has no historical profile values. Recover only from a
// process that can still prove it is the agent that launch started.
func (p *Runner) recoverCaptureContext(sess store.Session, sessionStore, tty string) *store.CaptureContext {
	if p.hooks == nil || tty == "" {
		return nil
	}
	agent, found, err := conversation.ReadAgent(p.hooks.AgentFile(sess.ID))
	stamp := store.LaunchStamp(sess.AgentLaunchedAt)
	if err != nil || !found || agent.Launch != stamp || agent.TTY != tty {
		return nil
	}
	if running, err := agent.Running(); err != nil || !running {
		return nil
	}
	proc := &process.Process{Pid: int32(agent.PID)}
	settings, err := proc.Environ()
	if err != nil {
		return nil
	}
	env := agentsession.ProcessEnv(settings)
	if env[hooks.EnvSessionID] != sess.ID || env[hooks.EnvLaunch] != strconv.FormatInt(stamp, 10) {
		return nil
	}
	cwd, err := proc.Cwd()
	if err != nil || !agentsession.SameStore(cwd, sess.Cwd) {
		return nil
	}
	launch := agentsession.Launch{Cwd: cwd, Env: env, Profile: sess.Choice.Profile}
	capture := launch.CaptureContext(sessionStore)
	if capture != nil {
		capture.LaunchStamp = stamp
		agentsession.IdentifyCLIStore(capture, env)
	}
	return capture
}
