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

	action := args[0]
	var event struct {
		AgentID string `json:"agent_id"`
	}
	switch action {
	case hookPermission, hookTool:
		if err := json.NewDecoder(input).Decode(&event); err != nil {
			return fmt.Errorf("read hook event: %w", err)
		}
	case hooks.Submitted, status.Idle, status.Working, status.Waiting, status.Finished, status.Errored, hookEnd, hookNotice:
	default:
		return fmt.Errorf("unknown hook status or action %q", action)
	}

	return hooks.WithStatusFile(path, func(file hooks.StatusFile) error {
		switch action {
		case hookEnd:
			return file.Remove()
		case hookPermission:
			if event.AgentID == "" {
				return file.Write(status.Waiting)
			}
			return file.Write(status.Waiting + " " + event.AgentID)
		case hookTool:
			if event.AgentID != "" {
				waiting, owner, err := waitingOwner(file)
				if err != nil || (waiting && owner != event.AgentID) {
					return err
				}
			}
			return file.Write(status.Working)
		case hookNotice:
			waiting, _, err := waitingOwner(file)
			if err != nil || waiting {
				return err
			}
			return file.Write(status.Waiting)
		default:
			return file.Write(action)
		}
	})
}

func waitingOwner(file hooks.StatusFile) (waiting bool, owner string, err error) {
	raw, err := file.Read()
	if errors.Is(err, fs.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	state, owner, _ := strings.Cut(string(raw), " ")
	return state == status.Waiting, owner, nil
}
