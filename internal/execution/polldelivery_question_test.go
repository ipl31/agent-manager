package execution

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/status"
)

func TestQueuedInputCanAnswerAQuestionAtThePrompt(t *testing.T) {
	m := buildModel(t)
	tool := m.cfg.Tools["send-tool"]
	tool.Rules = []config.Rule{
		{State: status.Waiting, Pattern: `Which file\?\n❯`, AcceptsReply: true},
		{State: status.Waiting, Pattern: "Enter to confirm"},
	}
	m.cfg.Tools["send-tool"] = tool
	engine, err := status.NewEngine(m.cfg)
	if err != nil {
		t.Fatal(err)
	}
	m.poller.engine = engine

	if err := m.spawnSession("send-tool", "worker", t.TempDir(), "", "pending.go", false, false); err != nil {
		t.Fatal(err)
	}
	sess, err := m.store.Get(m.sessionRows()[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	settledPane(t, m, sess.ID, "❯")
	messageID := queueMessage(t, m, sess.ID, "inbox.go")

	question := "Which file?\n❯ "
	dialog := "Enter to confirm\n" + question
	for _, tc := range []struct {
		name, pane string
		sent       bool
	}{
		{"dialog", dialog, false},
		{"question", question, true},
	} {
		if state, matched := engine.Match(sess.Tool, tc.pane); state != status.Waiting || !matched {
			t.Fatalf("%s: Match = %q, %v", tc.name, state, matched)
		}
		if sent, err := m.poller.maybeSendPendingInputWhenReady(sess, tc.pane, status.Waiting, true); err != nil || sent != tc.sent {
			t.Fatalf("%s: pending input sent = %v, err = %v", tc.name, sent, err)
		}
		if sent, err := m.poller.maybeDeliverInbox(sess, tc.pane, status.Waiting, true); err != nil || sent != tc.sent {
			t.Fatalf("%s: inbox message sent = %v, err = %v", tc.name, sent, err)
		}
	}
	if pending := sessionPendingInputs(t, m, sess.ID); len(pending) != 0 {
		t.Fatalf("submitted input is still queued: %q", pending)
	}
	message, err := m.store.Message(messageID, "sender01")
	if err != nil || message.DeliveredAt.IsZero() {
		t.Fatalf("inbox message has no delivery stamp: %+v, %v", message, err)
	}
	settledPane(t, m, sess.ID, "inbox.go")
}
