package execution

import (
	"errors"
	"testing"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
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

func TestVisibleRowSkipsWrappedRenameDirectiveEcho(t *testing.T) {
	cfg, err := config.Default()
	testenv.Must(t, err)
	engine, err := status.NewEngine(cfg)
	testenv.Must(t, err)
	runner := Runner{engine: engine}
	session := store.Session{Tool: "codex"}
	for _, firstLine := range []string{
		"Identify the whole task from the user's request, conversation",
		"First, run this exact shell command once, replacing <name> with",
		"Run this exact shell command once, replacing <name> with a short",
	} {
		pane := "› " + firstLine + "\n" +
			"  more of the prompt wrapped onto the next pane line.\n" +
			"• Ready when you are.\n" +
			"› Ask Codex to do anything\n" +
			"  gpt-5.1-codex default · /tmp/work"
		echoed, ok := engine.LastUserEcho(session.Tool, pane)
		if !ok || echoed != firstLine {
			t.Fatalf("fixture echo = %q, %t, want %q", echoed, ok, firstLine)
		}
		row := runner.visibleRow(session, pane)
		if row.prompt != "" || !row.promptAdrift || row.quote != "Ready when you are." {
			t.Fatalf("visible row with wrapped echo %q = %+v", firstLine, row)
		}
	}
}
