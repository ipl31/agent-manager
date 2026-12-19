package launch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestClaudeReviveFallsBackToNativeResumeForAHashedProject(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	part := strings.Repeat("review", 20)
	cwd := filepath.Join(t.TempDir(), part, part)
	testenv.Must(t, os.MkdirAll(cwd, 0o755))
	t.Chdir(cwd)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	projects := filepath.Join(cfg, "projects")
	// Claude 2.1.347 recorded a shortened slug ending in this hash. The
	// fixture gives the exact ID to the native fallback without rehashing cwd.
	hashed := filepath.Join(projects, strings.Repeat("review", 30)+"-yavmec")
	testenv.Must(t, os.MkdirAll(hashed, 0o755))
	testenv.Must(t, os.WriteFile(filepath.Join(hashed, "saved-id.jsonl"), []byte("{}\n"), 0o600))
	testenv.Must(t, os.Chmod(projects, 0o111))
	t.Cleanup(func() { testenv.Must(t, os.Chmod(projects, 0o755)) })
	if _, err := os.ReadDir(projects); !errors.Is(err, os.ErrPermission) {
		t.Skipf("cannot make projects search-only: %v", err)
	}
	var out, diagnostics strings.Builder
	testenv.Must(t, ClaudeReviveFlag(&out, &diagnostics, []string{"saved-id", "--session-id"}))
	if got := strings.TrimSpace(out.String()); got != config.ClaudeResumeFlag || !strings.Contains(diagnostics.String(), "trying Claude's resume") {
		t.Fatalf("flag = %q, diagnostics = %q, want native resume fallback", got, diagnostics.String())
	}
}
