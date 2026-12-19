package agentsession

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestClaudeProjectSlug(t *testing.T) {
	if got := claudeProjectSlug("/private/tmp/am_work.dir"); got != "-private-tmp-am-work-dir" {
		t.Fatalf("slug = %q", got)
	}
}

func TestClaudeConversationSavedLooksAcrossProjectsInTheLaunchConfig(t *testing.T) {
	cwd := t.TempDir()
	env := Env{"CLAUDE_CONFIG_DIR": "claude-config"}
	saved, err := ClaudeConversationSaved(cwd, "exact-id", env)
	testenv.Must(t, err)
	if saved {
		t.Fatal("found a transcript with no projects directory")
	}
	project := filepath.Join(cwd, env["CLAUDE_CONFIG_DIR"], "projects", "long-project-slug-with-a-hash")
	testenv.Must(t, os.MkdirAll(project, 0o755))
	testenv.Must(t, os.WriteFile(filepath.Join(project, "exact-id.jsonl"), []byte("{}\n"), 0o600))
	saved, err = ClaudeConversationSaved(cwd, "exact-id", env)
	testenv.Must(t, err)
	if !saved {
		t.Fatal("exact transcript was missed in another project")
	}
	saved, err = ClaudeConversationSaved(cwd, "other-id", env)
	testenv.Must(t, err)
	if saved {
		t.Fatal("a different transcript matched the missing ID")
	}
}

// The tail reader returns the newest kept user text and the newest
// assistant text block, stepping over tool results, sidechains and meta
// entries.
func TestClaudeTranscriptTail(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	cwd := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", claudeProjectSlug(resolvePath(cwd)))
	testenv.Must(t, os.MkdirAll(dir, 0o755))
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"first prompt"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"First reply."}]}}`,
		`{"type":"user","message":{"role":"user","content":"manager directive to skip"}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"ignored"}]}}`,
		`{"type":"user","isSidechain":true,"message":{"role":"user","content":"sidechain prompt"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Second reply.\nIt spans lines."}]}}`,
	}
	path := filepath.Join(dir, "abc.jsonl")
	testenv.Must(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644))
	keep := func(text string) string {
		if strings.HasPrefix(text, "manager directive") {
			return ""
		}
		return text
	}
	prompt, reply, ok := claudeTranscriptTail(path, keep)
	if !ok {
		t.Fatal("transcript should be readable")
	}
	if prompt != "first prompt" {
		t.Fatalf("prompt = %q, want the newest kept user text", prompt)
	}
	if reply != "Second reply.\nIt spans lines." {
		t.Fatalf("reply = %q, want the newest text block", reply)
	}
	if _, _, ok := claudeTranscriptTail(filepath.Join(dir, "missing.jsonl"), keep); ok {
		t.Fatal("missing transcript should not read ok")
	}
}
