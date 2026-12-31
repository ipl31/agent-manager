// Package apply is the runtime behind the fork, rename and move dialogs: the
// workers that branch a conversation, rename a group or a session, and the
// store and git writes they make. The cards in package dialogs paint the
// forms; the root keeps the handlers that apply an outcome to the loaded
// workspace, the Rail and the surface stack.
package apply

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/git"
	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// Sources is what a worker reaches off the update path: the store it writes,
// the repository the worktree branch lives in, the loaded configuration, the
// panes it relabels, and the launch runway a fork needs.
type Sources struct {
	Store     *store.Store
	Git       *git.Driver
	Config    config.Config
	Panes     Labels
	Lifecycle *sessioncmd.Lifecycle
	Driver    *tmux.Driver
}

// Preflight resolves a rename's default path.
type Preflight interface {
	Resolve(raw string, fallbacks []string) (string, bool)
}

type Labels interface {
	Exists(id string) bool
	SetLabel(id, label string) error
}

func newID() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405")))
	}
	return hex.EncodeToString(buf)
}
