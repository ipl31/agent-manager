package execution

import (
	"errors"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

// rowLines only asks for a transcript after KeepsTranscript, so a style
// that has none is not a missing file. Swallowing that error hides a
// caller that asked for a record this package does not read.
func TestResolveTranscriptReturnsAStyleItDoesNotRead(t *testing.T) {
	_, err := resolveTranscript("cursor", t.TempDir(), "", "sess")
	if !errors.Is(err, agentsession.ErrNoTranscript) {
		t.Fatalf("err = %v, want ErrNoTranscript", err)
	}
}

func TestVisibleRowDistinguishesWrappedRenameEchoesFromUserPrompts(t *testing.T) {
	cfg, err := config.Default()
	testenv.Must(t, err)
	engine, err := status.NewEngine(cfg)
	testenv.Must(t, err)
	runner := Runner{engine: engine}
	session := store.Session{Tool: "codex"}
	for _, tc := range []struct {
		name, firstLine, continuation string
		narrow, manager               bool
	}{
		{"initial at 28 columns", "[agent-manager] Identify", "the whole task from the", true, true},
		{"shell note at 28 columns", "[agent-manager] Other", "agent sessions may be", true, true},
		{"task-first legacy", "Identify the whole task from the user's request, conversation", "context and project instructions.", false, true},
		{"initial legacy", "First, run this exact shell command once, replacing <name> with", "a short kebab-case name.", false, true},
		{"deferred legacy", "Run this exact shell command once, replacing <name> with a short", "kebab-case name.", false, true},
		{"genuine prompt", "Identify the whole task from these meeting notes.", "", false, false},
		{"genuine prompt at 28 columns", "Identify the whole task", "from these meeting notes.", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pane := "› " + tc.firstLine + "\n"
			if tc.continuation != "" {
				pane += "  " + tc.continuation + "\n"
			}
			pane += "• Ready when you are.\n" +
				"› Ask Codex to do anything\n" +
				"  gpt-5.1-codex default"
			if tc.narrow {
				for _, line := range strings.Split(pane, "\n") {
					if len([]rune(line)) > 28 {
						t.Fatalf("fixture line exceeds the 28-column pane: %q", line)
					}
				}
			}
			echoed, ok := engine.LastUserEcho(session.Tool, pane)
			if !ok || echoed != tc.firstLine {
				t.Fatalf("fixture echo = %q, %t, want %q", echoed, ok, tc.firstLine)
			}
			want := tc.firstLine
			if tc.manager {
				want = ""
			}
			row := runner.visibleRow(session, pane)
			if row.prompt != want || row.promptAdrift != tc.manager || row.quote != "Ready when you are." {
				t.Fatalf("visible row with echo %q = %+v, want prompt %q and promptAdrift=%t", tc.firstLine, row, want, tc.manager)
			}
		})
	}
}

func TestLaunchNotesFitTheNarrowEchoMarker(t *testing.T) {
	for _, note := range []string{
		launch.RenameDirective, launch.DeferredRenameDirective, launch.RenameAvailableNote,
		launch.ProactiveCoordinationNote, launch.OnRequestCoordinationNote,
	} {
		if fragment := note[:26]; !isManagerEcho(fragment) {
			t.Fatalf("first 26 columns of launch note %q were treated as a user prompt", fragment)
		}
	}
}
