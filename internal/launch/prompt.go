package launch

import "strings"

func DeliveredPrompt(text string) string {
	if IsStandaloneNote(text) {
		return ""
	}
	for _, note := range []string{ProactiveCoordinationNote, OnRequestCoordinationNote} {
		text = strings.TrimPrefix(text, note+"\n\n")
	}
	text = strings.TrimPrefix(text, RenameDirective+"\n\n")
	return strings.TrimPrefix(text, RenameAvailableNote+"\n\n")
}

func IsStandaloneNote(text string) bool {
	return text == DeferredRenameDirective || text == ProactiveCoordinationNote || text == OnRequestCoordinationNote
}
