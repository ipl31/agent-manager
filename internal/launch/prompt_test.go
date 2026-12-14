package launch

import "testing"

// The launch notes are the manager's words, not a task: a decorated first
// prompt sheds them, and a note delivered on its own records nothing.
func TestTypedPromptStripsLaunchNotes(t *testing.T) {
	for _, note := range []string{ProactiveCoordinationNote, OnRequestCoordinationNote, proactiveCoordinationNote, onRequestCoordinationNote, legacyProactiveCoordinationNote} {
		decorated := note + "\n\n" + RenameDirective + "\n\nfix the login flow"
		if got := DeliveredPrompt(decorated); got != "fix the login flow" {
			t.Fatalf("typedPrompt with note %q = %q, want the bare task", note, got)
		}
		if got := DeliveredPrompt(note); got != "" {
			t.Fatalf("a bare note should record nothing, got %q", got)
		}
	}
	if got := DeliveredPrompt(DeferredRenameDirective); got != "" {
		t.Fatalf("a bare directive should record nothing, got %q", got)
	}
	for _, userPrompt := range []string{"plain prompt", "Identify the whole task from these meeting notes.", "[agent-manager] quoted label"} {
		if got := DeliveredPrompt(userPrompt); got != userPrompt {
			t.Fatalf("undecorated prompt %q became %q", userPrompt, got)
		}
	}
}

func TestDeliveredPromptStripsHierarchyAndPreviousWording(t *testing.T) {
	const task = "Review this PR\n\nInclude the test plan."
	context := "\n" + hierarchyPrefix + `"Acme" ("quotes\n\nare escaped") > "Bugs"`
	for _, prefix := range []string{RenameDirective + context, renameDirective + context, legacyRenameDirective, RenameAvailableNote, renameAvailableNote} {
		if got := DeliveredPrompt(prefix + "\n\n" + task); got != task {
			t.Fatalf("delivered prompt = %q, want %q", got, task)
		}
	}
	for _, note := range []string{DeferredRenameDirective + context, deferredRenameDirective + context, legacyDeferredRenameDirective} {
		if got := DeliveredPrompt(note); got != "" {
			t.Fatalf("manager note recorded as a prompt: %q", got)
		}
	}
}
