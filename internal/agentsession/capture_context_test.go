package agentsession

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestOpenCodeCaptureDiscoversAndPinsAWrapperStore(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	bin, cwd := t.TempDir(), t.TempDir()
	teamDB := filepath.Join(t.TempDir(), "team.db")
	fallback := filepath.Join(t.TempDir(), "fallback.db")
	paths := `#!/bin/sh
export OPENCODE_DB="${TEAM_DB:-$OTHER_DB}"
case "$1" in
	debug) printf '%s\n' "$OPENCODE_DB" ;;
	session)
		[ "$OPENCODE_DB" = "$TEAM_DB" ] && [ -n "$TEAM_DB" ] || exit 2
		printf '[{"id":"team-session","directory":"%s","created":100,"updated":200}]\n' "$PWD"
		;;
esac
`
	testenv.Must(t, os.WriteFile(filepath.Join(bin, "opencode"), []byte(paths), 0o700))
	launch := Launch{Cwd: cwd, Env: Env{"PATH": bin, "TEAM_DB": teamDB, "OTHER_DB": fallback, "TEST_CREDENTIAL": "keep-out"}}
	capture := launch.CaptureContext("opencode")
	IdentifyCLIStore(capture, launch.Env)
	if capture.Path != teamDB || capture.Env["OPENCODE_DB"] != teamDB || capture.Env["TEST_CREDENTIAL"] != "" {
		t.Fatalf("capture context = %+v", capture)
	}
	t.Setenv("TEAM_DB", fallback)
	snapshot, ok := Snapshot("opencode", Launch{Cwd: cwd, Capture: capture})
	if !ok || snapshot["team-session"] == 0 {
		t.Fatalf("snapshot = %v, %v, want team-session", snapshot, ok)
	}
}

func TestCaptureStoreIdentityDoesNotSplitAliases(t *testing.T) {
	if got := StoreIdentity(""); got != "" {
		t.Fatalf("unknown store identity = %q", got)
	}
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	testenv.Must(t, os.WriteFile(first, nil, 0o600))
	if err := os.Link(first, second); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if !SameStore(first, second) {
		t.Fatal("two paths to the same file were treated as separate stores")
	}
}

func TestKiroInvalidHomesUseTheDefaultStoreIdentity(t *testing.T) {
	home := t.TempDir()
	for _, value := range []string{"work", "personal", "", home, filepath.Dir(home), filepath.VolumeName(home) + string(filepath.Separator)} {
		launch := Launch{Cwd: t.TempDir(), Env: Env{"HOME": home, "USERPROFILE": home, "KIRO_HOME": value}}
		if path := launch.CaptureContext("kiro").Path; path != filepath.Join(home, ".kiro") {
			t.Fatalf("KIRO_HOME %q produced store %q", value, path)
		}
	}
}
