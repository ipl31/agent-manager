package sessioncmd

import (
	"fmt"
	"os"
	"testing"

	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// TestMain drops an inherited GIT_DIR and its siblings, which would point
// the temp repos these tests build at the repo running them.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == launch.ClaudeReviveFlagCommand {
		if err := launch.ClaudeReviveFlag(os.Stdout, os.Stderr, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	tmux.ConfigFile = os.DevNull
	if err := testenv.IsolateGit(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
