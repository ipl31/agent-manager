package tmux

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LockWorkspace serializes workspace shutdown with launches on the same
// socket, including launches from other manager, CLI and MCP processes.
func (d *Driver) LockWorkspace(shutdown bool) (func(), error) {
	path := d.workspaceLockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("opening workspace lock: %w", err)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening workspace lock: %w", err)
	}
	acquired, err := tryWorkspaceLock(file, shutdown)
	if acquired {
		return func() { _ = file.Close() }, nil
	}
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("locking workspace: %w", err)
	}
	if shutdown {
		return nil, errors.New("a session launch or workspace shutdown is in progress; try again when it finishes")
	}
	return nil, errors.New("workspace shutdown in progress; try launching again afterward")
}

func (d *Driver) ManagedSessionIDs() ([]string, error) {
	out, err := d.run("list-sessions", "-F", "#{session_name}")
	if err != nil {
		if noServer(out) || (strings.TrimSpace(out) == "" && sessionMissingExit(err)) {
			return nil, nil
		}
		return nil, err
	}
	return parseManagedSessionIDs(out)
}

func parseManagedSessionIDs(out string) ([]string, error) {
	if out == "" {
		return nil, nil
	}
	var ids []string
	// psmux prints an empty row if a live server does not answer its
	// session-name request. Drop only the record terminator.
	for _, row := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		name := strings.TrimSpace(row)
		if name == "" || name == prefix {
			return nil, errors.New("tmux returned an unreadable session name")
		}
		if id, managed := strings.CutPrefix(name, prefix); managed {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// WorkspaceHost checks the terminal environment and the process tree. A
// nested tmux or a shell that cleared TMUX can hide the original pane.
func (d *Driver) WorkspaceHost() (string, error) {
	id, err := d.SessionOfPane(os.Getenv("TMUX"), os.Getenv("TMUX_PANE"))
	if err != nil || id != "" {
		return id, err
	}
	id, seen, err := d.SessionOfProcess(os.Getpid(), os.Getppid())
	if err != nil || seen {
		return id, err
	}
	return "", errors.New("could not verify which terminal hosts Agent Manager")
}
