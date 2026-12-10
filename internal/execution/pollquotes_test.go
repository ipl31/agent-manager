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
	const wrappedRule = "────────────────────\n────────────────────\n"
	const prompt = "Reply with exactly this sentence and nothing else: Tea, good choice."
	const echo = rule + "● " + prompt + "\n" + rule
	const queue = "\n  Queued for the next turn: Also, after that finishes, tell me\n" +
		"what a terminal multiplexer is.\n\n"
	const spanishQueue = "  En cola para el siguiente turno: Primer párrafo\n\nSegundo párrafo\n" +
		" Cola · 1 en cola · /queue list · Ctrl+R contraer\n 1. Primer párrafo Segundo párrafo\n"
	const clippedAnswer = "❯ Example command\n" + rule + "❯ Ask anything\n"
	const busy = rule + "☤ ❯ msg=interrupt · /queue · /bg · /steer · Ctrl+C cancel\n" + rule
	const answer = "Tea, good choice."
	const waitingWords = "Why does it say type your answer and press Enter?"
	const stream = rule + "\x1b[1m☤ Hermes\x1b[0m\n\x1b[38;5;230mThe first reply row.\x1b[39m\n"
	const streamQueue = "  En cola para el siguiente turno: First paragraph\n\nSecond queue paragraph.\n"
	const active = "── ⠏ Working… · 4s ────────────────\n☤ ❯ Type to redirect this turn\n" + rule
	const reply = "╭─ ☤ Hermes ─────╮\n" + answer + "\n╰────────────────╯\n" +
		" ☤ model │ ctx -- │ ⏲ 2s\n" + rule + "❯ Ask anything, or type / for commands…\n" + rule
	for _, tc := range []struct {
		name, visible, deep, wantReply, wantPrompt string
	}{
		{"prompt only", echo + busy, "", "", prompt},
		{"framed prompt quotes a waiting rule", rule + "● " + waitingWords + "\n" + rule + busy, "", "", waitingWords},
		{"queue interrupts styled streaming reply before dock paints", echo + stream + streamQueue + active, "", "The first reply row.", prompt},
		{"streaming reply resumes after queue", echo + stream + streamQueue + "\x1b[38;5;230mThe second reply row.\x1b[39m\n" + active, "", "The second reply row.", prompt},
		{"streamed answer can start with an indented label", echo + stream + "\x1b[38;5;230m  Note: Answer text.\x1b[39m\n" + active, "", "Note: Answer text.", prompt},
		{"collapsed queue dock", echo + stream + streamQueue + "1 queued · Ctrl+R restore · next: First paragraph…\n" + active, "", "The first reply row.", prompt},
		{"clipped expanded queue dock", echo + stream + streamQueue + " Queue · 1 queued · /que…\n 1. First paragraph abou…\n" + active, "", "The first reply row.", prompt},
		{"narrow composer leaves out its prompt glyph", echo + stream + streamQueue + " Queue · 1 queued · /que…\n 1. First paragraph abou…\n── ⠏ Working… · 4s ──────\n☤ Type to redirect this tu\n", "", "The first reply row.", prompt},
		{"composer is temporarily missing during redraw", "Second queue paragraph.\n\n", echo + stream + streamQueue + active, "The first reply row.", prompt},
		{"redraw has no readable frame in history", "Second queue paragraph.\n\n", "\n\n", "", ""},
		{"wrapped queue", echo + queue + busy, "", "", prompt},
		{"multiline queue", echo + "  Queued for the next turn: First paragraph\n\nSecond paragraph\n" + busy, "", "", prompt},
		{"localized acknowledgement", echo + "  En cola para el siguiente turno: Primer párrafo\nSegundo párrafo\n" + busy, "", "", prompt},
		{"localized dock", echo + " Cola · 1 en cola · /queue list · Ctrl+R contraer\n 1. Primer párrafo\n" + busy, "", "", prompt},
		{"localized dock with trailing count", echo + " Очередь · в очереди: 1 · /queue list · Ctrl+R\n 1. Следующий запрос\n" + busy, "", "", prompt},
		{"localized multiline queue and dock", echo + spanishQueue + busy, "", "", prompt},
		{"dock beneath a streaming reply heading", echo + rule + "☤ Hermes\n Cola · 1 en cola · /queue list · Ctrl+R contraer\n 1. Primer párrafo\n" + busy, "", "", prompt},
		{"fullwidth acknowledgement separator", echo + "  已排入下一回合：第一段\n\n第二段\n" + busy, "", "", prompt},
		{"wrapped queue clipped at top", "what a terminal multiplexer is.\n\n" + busy, echo + queue + busy, "", prompt},
		{"queue heading in history without prompt", "what a terminal multiplexer is.\n\n" + busy, queue + busy, "", ""},
		{"reply visible", echo + queue + reply, "", answer, prompt},
		{"prompt in history", reply, echo + queue + reply, answer, prompt},
		{"chevron answer clipped at top", clippedAnswer, echo + rule + "☤ Hermes\n" + clippedAnswer, "❯ Example command", prompt},
		{"skin prompt marker", rule + "> Submitted prompt\n" + rule + "☤ > Working\n", "", "", "Submitted prompt"},
		{"short rule inside prompt", rule + "❯ Explain this diagram\n───\nlast prompt row\n" + busy, "", "", "Explain this diagram"},
		{"wrapped rule frames the prompt", wrappedRule + "❯ Explain this diagram\n───\nlast prompt row\n" + wrappedRule + busy, "", "", "Explain this diagram"},
		{"colon in framed reply", echo + rule + "☤ Hermes\nDetails follow.\n\n  Note: This is the answer.\n" + rule + "❯ Ask anything\n", "", "Note: This is the answer.", prompt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, echoed := poller.rowLines(t.Context(), session, tc.visible, "", map[string]string{session.ID: tc.deep})
			if reply != tc.wantReply || echoed != tc.wantPrompt {
				t.Errorf("rowLines = (%q, %q), want (%q, %q)", reply, echoed, tc.wantReply, tc.wantPrompt)
			}
		})
	}
}
