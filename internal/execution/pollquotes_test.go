package execution

import (
	"errors"
	"testing"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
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

func TestHermesRowLines(t *testing.T) {
	cfg, err := config.Default()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := status.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	poller := New(Dependencies{Engine: engine}, OptionsFromConfig(cfg))
	session := store.Session{ID: "hermes-test", Tool: "hermes"}
	const rule = "────────────────────────────────────────\n"
	const prompt = "Reply with exactly this sentence and nothing else: Tea, good choice."
	const echo = rule + "● " + prompt + "\n" + rule
	const queue = "\n  Queued for the next turn: Also, after that finishes, tell me\n" +
		"what a terminal multiplexer is.\n\n"
	const busy = rule + "☤ ❯ msg=interrupt · /queue · /bg · /steer · Ctrl+C cancel\n" + rule
	const answer = "Tea, good choice."
	const reply = "╭─ ☤ Hermes ─────╮\n" + answer + "\n╰────────────────╯\n" +
		" ☤ model │ ctx -- │ ⏲ 2s\n" + rule + "❯ Ask anything, or type / for commands…\n" + rule
	for _, tc := range []struct {
		name, visible, deep, wantReply string
	}{
		{"prompt only", echo + busy, "", ""},
		{"wrapped queue", echo + queue + busy, "", ""},
		{"wrapped queue clipped at top", "what a terminal multiplexer is.\n\n" + busy, echo + queue + busy, ""},
		{"reply visible", echo + queue + reply, "", answer},
		{"prompt in history", reply, echo + queue + reply, answer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, echoed := poller.rowLines(t.Context(), session, tc.visible, "", map[string]string{session.ID: tc.deep})
			if reply != tc.wantReply || echoed != prompt {
				t.Errorf("rowLines = (%q, %q), want (%q, %q)", reply, echoed, tc.wantReply, prompt)
			}
		})
	}
}
