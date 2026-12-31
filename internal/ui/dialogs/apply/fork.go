package apply

import (
	"maps"
	"slices"

	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/store"
)

// ForkRequest freezes a fork dialog submission: the source's manager id,
// conversation and worktree ownership, the typed name, and the dialog
// generation it was submitted from. The worker re-reads the source by
// manager id to validate liveness; a source restarted or moved while the
// fork was queued is refused, and the fork targets the captured identity,
// not the replacement. A conversation the running agent reported switching
// to is followed. A retry keeps the child id and pane the first attempt
// captured, so a second submit does not fork twice.
type ForkRequest struct {
	ChildID     string
	Source      store.Session
	Name        string
	Gen         int
	KnownForkID string
	Pane        sessioncmd.PaneSize
}

// Copy owns the request's mutable source fields, so a later edit of the row
// the dialog captured cannot retarget the queued work.
func (f ForkRequest) Copy() ForkRequest {
	f.Source.PendingInputs = slices.Clone(f.Source.PendingInputs)
	f.Source.RelaunchSnapshot = maps.Clone(f.Source.RelaunchSnapshot)
	return f
}

func (f *ForkRequest) MintChildID() { f.ChildID = newID() }

func Fork(s Sources, request ForkRequest) (sessioncmd.ForkOutcome, error) {
	forker := sessioncmd.Forker{Store: s.Store, Config: s.Config, Driver: s.Driver, Lifecycle: s.Lifecycle}
	return forker.Fork(request.Source, request.Name, request.ChildID, request.KnownForkID, request.Pane)
}
