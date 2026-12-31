package sessioncmd

import (
	"errors"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/store"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func openForkTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestExpandForkCommandQuotesPlaceholders(t *testing.T) {
	got := expandForkCommand("tool --fork {id} --new {new_id} --name {name} --file {session_file}", "source", "new", "Sam's fork", "/store/session.jsonl")
	want := "tool --fork 'source' --new 'new' --name 'Sam'\\''s fork' --file '/store/session.jsonl'"
	if goruntime.GOOS == "windows" {
		// The pane shell is PowerShell, which doubles a quote inside a
		// single-quoted string.
		want = "tool --fork 'source' --new 'new' --name 'Sam''s fork' --file '/store/session.jsonl'"
	}
	if got != want {
		t.Fatalf("fork command = %q, want %q", got, want)
	}
}

func TestValidateForkSourceRefusesWhatTheToolCannotDo(t *testing.T) {
	source := store.Session{Name: "source", AgentSessionID: "conversation"}
	for name, tc := range map[string]struct {
		tool config.CLI
		want string
	}{
		"no command":       {config.CLI{}, "has no fork_command"},
		"no placeholder":   {config.CLI{ForkCommand: "tool --fork latest"}, "must reference the source"},
		"no conversation":  {config.CLI{ForkCommand: "tool {id}"}, "no captured conversation id"},
		"session file":     {config.CLI{ForkCommand: "tool {session_file}"}, "its folder does not say where that file is"},
		"a working source": {config.CLI{ForkCommand: "tool {id}"}, ""},
	} {
		subject := source
		if name == "no conversation" {
			subject.AgentSessionID = ""
		}
		err := validateForkSource("tool", tc.tool, subject)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: error = %v, want it to say %q", name, err, tc.want)
		}
	}
}

func TestForkSourceRefusesAToolPaneAndAnUnknownName(t *testing.T) {
	cfg := config.Config{
		CLIs:  map[string]config.CLI{"agent": {ForkCommand: "agent {id}"}},
		Tools: map[string]config.Tool{"terminal": {}},
	}
	for name, tc := range map[string]struct {
		tool string
		want string
	}{
		"a tool pane":    {"terminal", "is a shell"},
		"unknown name":   {"removed", "no longer configured"},
		"a forkable CLI": {"agent", ""},
	} {
		_, err := ForkSource(cfg, store.Session{Name: "source", Tool: tc.tool, AgentSessionID: "conversation"})
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: error = %v, want it to say %q", name, err, tc.want)
		}
	}
}

func TestForkRefusesASourceThatRestartedWhileQueued(t *testing.T) {
	st := openForkTestStore(t)
	if err := st.CreateSession(store.Session{ID: "source", Name: "source", Tool: "agent", Cwd: t.TempDir()}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	source, err := st.Get("source")
	testenv.Must(t, err)
	testenv.Must(t, st.SetAgentSessionID("source", "restarted-conversation"))
	testenv.Must(t, st.SetAgentLaunchedAt("source", time.Now()))

	_, err = (Forker{Store: st, Lifecycle: placedLauncher{}, Config: config.Config{CLIs: map[string]config.CLI{"agent": {Command: "cat", ForkCommand: "tool {id}"}}}}).Fork(source, "child", "", "", PaneSize{})
	if err == nil || !strings.Contains(err.Error(), "changed while the fork was in the queue") {
		t.Fatalf("restarted source error = %v", err)
	}
}

func TestForkRefusesAWorkingDirectoryThatDied(t *testing.T) {
	st := openForkTestStore(t)
	source := store.Session{ID: "source", Name: "source", Tool: "agent", Cwd: filepath.Join(t.TempDir(), "missing"), AgentSessionID: "conversation"}
	if err := st.CreateSession(source); err != nil {
		t.Fatalf("create session: %v", err)
	}

	_, err := (Forker{Store: st, Lifecycle: placedLauncher{}, Config: config.Config{CLIs: map[string]config.CLI{"agent": {ForkCommand: "tool {id}"}}}}).Fork(source, "child", "", "", PaneSize{})
	if err == nil || !strings.Contains(err.Error(), "working directory no longer exists") {
		t.Fatalf("dead directory error = %v", err)
	}
}

func TestNewForkIsTheOneTheEarlierListingLacked(t *testing.T) {
	since := time.Now()
	for name, tc := range map[string]struct {
		recorded []string
		err      error
		want     string
	}{
		"a fork the earlier listing lacked": {recorded: []string{"busy-fork", "new-fork"}, want: "new-fork"},
		"every fork known":                  {recorded: []string{"busy-fork"}},
		"an unreadable store":               {recorded: []string{"new-fork"}, err: errors.New("unreadable")},
	} {
		tool := config.CLI{Adapter: config.Adapter{Forks: func(_ agentsession.Launch, id string, from time.Time) ([]string, error) {
			if id != "source" || !from.Equal(since.Add(-agentsession.ClockSlack)) {
				t.Errorf("%s: forks asked of %q since %v", name, id, from)
			}
			return tc.recorded, tc.err
		}}}
		id, ok := newFork(tool, agentsession.Launch{}, "source", since, []string{"busy-fork"})
		if id != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: newFork = %q, %v; want %q", name, id, ok, tc.want)
		}
	}
}

// placedLauncher accepts every placement and launches nothing, for a fork
// the test stops before its launch.
type placedLauncher struct{}

func (placedLauncher) Launch(LaunchRequest) (LaunchResult, error) {
	return LaunchResult{}, errors.New("placedLauncher launches nothing")
}

func (placedLauncher) ValidatePlacement(store.Session) error { return nil }

func TestConfirmedForkChecksPlacementAndConversationOnTheWorkerRead(t *testing.T) {
	st := openForkTestStore(t)
	source := store.Session{ID: "source", Name: "source", Tool: "agent", Group: "confirmed", Cwd: t.TempDir(), AgentSessionID: "original"}
	testenv.Must(t, st.CreateGroup("confirmed", ""))
	testenv.Must(t, st.CreateGroup("moved", ""))
	testenv.Must(t, st.CreateSession(source))
	source, err := st.Get(source.ID)
	testenv.Must(t, err)
	placement := forkPlacement(source)
	forker := Forker{Store: st, Lifecycle: placedLauncher{}}

	testenv.Must(t, st.MoveSession(source.ID, "moved"))
	moved, err := st.Get(source.ID)
	testenv.Must(t, err)
	// The host's first read can already see the move. The dialog still
	// confirms the placement that was shown when it opened.
	if _, err := forker.fork(moved, "child", "", "", PaneSize{}, source.AgentSessionID, placement); err == nil || !strings.Contains(err.Error(), "changed placement") {
		t.Fatalf("fork after move = %v", err)
	}

	testenv.Must(t, st.MoveSession(source.ID, source.Group))
	testenv.Must(t, st.SetAgentSessionID(source.ID, "replacement"))
	if _, err := forker.fork(source, "child", "", "", PaneSize{}, source.AgentSessionID, placement); err == nil || !strings.Contains(err.Error(), "changed conversations") {
		t.Fatalf("fork after a same-launch conversation switch = %v", err)
	}
}
