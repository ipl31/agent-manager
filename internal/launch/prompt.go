package launch

import "strings"

// Saved launch and pending prompts can still carry the previous wording.
const legacyRenameDirective = `First, run this exact shell command once, replacing <name> with a short 2-4 word kebab-case name for the broad feature or theme of this whole session (not one subtask of a larger feature): agent-manager rename "<name>". Run rename only this once. Do not rename again later in the conversation unless the user explicitly asks you to rename; if they do, pick a broad name from context, not a narrow step. Then do the task:`

const legacyDeferredRenameDirective = `Run this exact shell command once, replacing <name> with a short 2-4 word kebab-case name for the broad feature or theme of this whole session (not one subtask of a larger feature): agent-manager rename "<name>". Run rename only this once. Do not rename again later in the conversation unless the user explicitly asks you to rename; if they do, pick a broad name from context, not a narrow step. Then continue.`

const legacyProactiveCoordinationNote = `Other agent sessions may be running beside you in Agent Manager: run "agent-manager help" in your shell for the subcommands that list them, message them, share a task list and reserve the files you are about to edit.`

func DeliveredPrompt(text string) string {
	header, rest, _ := strings.Cut(text, "\n\n")
	switch strings.TrimPrefix(header, ManagerMessagePrefix) {
	case proactiveCoordinationNote, onRequestCoordinationNote, legacyProactiveCoordinationNote:
		text = rest
		header, rest, _ = strings.Cut(text, "\n\n")
	}
	directive, _, _ := strings.Cut(header, "\n"+hierarchyPrefix)
	switch strings.TrimPrefix(directive, ManagerMessagePrefix) {
	case renameDirective, deferredRenameDirective, legacyRenameDirective, legacyDeferredRenameDirective, renameAvailableNote:
		return rest
	default:
		return text
	}
}
