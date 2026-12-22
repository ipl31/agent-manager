package sessioncmd

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/YoanWai/agent-manager/internal/store"
)

// startTracked starts a new pane and writes its row under the lifecycle
// lock. Archive reads a parent's terminals once and archives the parent
// last, so a terminal placed in between would stay live under an archived
// row; under the lock the placement is checked where no archive is halfway
// through it.
func (l *Lifecycle) startTracked(sess store.Session, besideID, command string, env map[string]string, size PaneSize) error {
	release, err := l.runtime.Store.LockLifecycle()
	if err != nil {
		return err
	}
	defer release()
	if err := l.ValidatePlacement(sess); err != nil {
		return err
	}
	return holdTermination(func() error {
		if err := l.createPane(sess, command, env, size); err != nil {
			return err
		}
		create := l.runtime.Store.CreateActiveSession
		if besideID != "" {
			create = func(row store.Session) error {
				return l.runtime.Store.CreateActiveSessionBeside(row, besideID)
			}
		}
		if err := create(sess); err != nil {
			killErr := l.killPane(sess.ID)
			_ = l.runtime.Hooks.Remove(sess.ID)
			if killErr != nil {
				return errors.Join(err, fmt.Errorf("pane %s is still running and has no row: %w", sess.ID, killErr))
			}
			return err
		}
		return nil
	})
}

// terminationSignals are the ones that end a command whose own pane closes
// under it, as a terminal opened from inside a session does when that
// session is archived or killed.
var terminationSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// holdTermination keeps a signal from ending the process between a pane
// starting and its row being written or the pane rolled back, where nothing
// would ever track or stop the pane. The signal is raised again once section
// returns. Windows cannot signal its own process, so there an interrupt
// caught here is dropped; a console closing still ends it after its grace.
func holdTermination(section func() error) error {
	caught := make(chan os.Signal, len(terminationSignals))
	signal.Notify(caught, terminationSignals...)
	err := section()
	signal.Stop(caught)
	select {
	case sig := <-caught:
		if self, findErr := os.FindProcess(os.Getpid()); findErr == nil {
			_ = self.Signal(sig)
		}
	default:
	}
	return err
}
