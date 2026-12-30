package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/status"
)

const (
	hookPermission = "permission"
	hookNotice     = "notice"
	hookTool       = "tool"
	hookEnd        = "end"
)

// HookStatus applies a status hook without opening the manager's profile.
func HookStatus(args []string, input io.Reader) error {
	if len(args) != 1 {
		return errors.New("hook-status expects one status or action")
	}
	path := os.Getenv(hooks.EnvStatusFile)
	if path == "" {
		return fmt.Errorf("%s is unset", hooks.EnvStatusFile)
	}

	state := args[0]
	switch state {
	case hooks.Submitted, status.Idle, status.Working, status.Waiting, status.Finished, status.Errored:
	case hookEnd:
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	case hookPermission, hookTool:
		var event struct {
			AgentID string `json:"agent_id"`
		}
		if err := json.NewDecoder(input).Decode(&event); err != nil {
			return fmt.Errorf("read hook event: %w", err)
		}
		if state == hookPermission {
			state = status.Waiting
			if event.AgentID != "" {
				state += " " + event.AgentID
			}
		} else {
			state = status.Working
			if event.AgentID != "" {
				waiting, owner, err := waitingOwner(path)
				if err != nil || (waiting && owner != event.AgentID) {
					return err
				}
			}
		}
	case hookNotice:
		waiting, _, err := waitingOwner(path)
		if err != nil || waiting {
			return err
		}
		state = status.Waiting
	default:
		return fmt.Errorf("unknown hook status or action %q", state)
	}
	return hooks.WriteWhole(path, state)
}

func waitingOwner(path string) (waiting bool, owner string, err error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	state, owner, _ := strings.Cut(string(raw), " ")
	return state == status.Waiting, owner, nil
}
