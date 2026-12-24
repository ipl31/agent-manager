package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/deps"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestCheckInstalledAcceptsPresentBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("looks up a Unix shell")
	}
	if err := CheckInstalled("sh -c true"); err != nil {
		t.Fatalf("present binary: %v", err)
	}
}

func TestCheckInstalledSkipsEmptyCommand(t *testing.T) {
	if err := CheckInstalled(""); err != nil {
		t.Fatalf("empty command: %v", err)
	}
}

func TestCheckInstalledRejectsMissingBinary(t *testing.T) {
	err := CheckInstalled("am-missing-cli-xyz --flag")
	var missing MissingToolError
	if !errors.As(err, &missing) {
		t.Fatalf("got %v", err)
	}
	if missing.Binary != "am-missing-cli-xyz" {
		t.Fatalf("binary = %q", missing.Binary)
	}
	if !strings.Contains(err.Error(), "install") {
		t.Fatalf("error should name how to install, got %q", err)
	}
}

func TestCheckInstalledNamesOfficialInstaller(t *testing.T) {
	orig := lookPath
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	t.Cleanup(func() { lookPath = orig })

	err := CheckInstalled("claude")
	var missing MissingToolError
	if !errors.As(err, &missing) {
		t.Fatalf("got %v", err)
	}
	if missing.Binary != "claude" {
		t.Fatalf("binary = %q", missing.Binary)
	}
	if official := deps.Command("claude"); official == "" || !strings.Contains(err.Error(), official) {
		t.Fatalf("error = %q", err)
	}
}

func TestCheckInstalledKeepsLookupErrors(t *testing.T) {
	orig := lookPath
	denied := errors.New("permission denied")
	lookPath = func(string) (string, error) { return "", denied }
	t.Cleanup(func() { lookPath = orig })

	err := CheckInstalled("claude")
	if !errors.Is(err, denied) {
		t.Fatalf("got %v", err)
	}
	var missing MissingToolError
	if errors.As(err, &missing) {
		t.Fatalf("lookup errors must not become MissingToolError")
	}
}

// stubWSL puts the check in a WSL distro whose Windows drives are the
// given directories, so a table can build both sides of PATH on any OS.
func stubWSL(t *testing.T, windowsDirs ...string) {
	t.Helper()
	originalWSL, originalMount := isWSL, onWindowsMount
	isWSL = func() bool { return true }
	onWindowsMount = func(path string) (bool, error) {
		for _, dir := range windowsDirs {
			// The check resolves symlinks before asking, and a temp
			// directory on macOS sits behind one.
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return false, err
			}
			if strings.HasPrefix(path, resolved+string(filepath.Separator)) {
				return true, nil
			}
		}
		return false, nil
	}
	t.Cleanup(func() { isWSL, onWindowsMount = originalWSL, originalMount })
}

// installBinary drops an executable of the given name into a new
// directory and returns both, so a test can place it on PATH.
func installBinary(t *testing.T, name string) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, name)
	testenv.Must(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	return dir, path
}

// Every built-in agent CLI is a bare command name, so each one resolves
// to a Windows install on the interop PATH the same way.
func TestCheckInstalledUnderWSLRejectsAWindowsOnlyInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	for _, tool := range []string{"claude", "codex", "opencode", "grok", "gemini", "agy", "hermes", "pi", "cmd", "muse", "omp", "cursor-agent", "kiro-cli", "copilot"} {
		t.Run(tool, func(t *testing.T) {
			windows, path := installBinary(t, tool)
			stubWSL(t, windows)
			t.Setenv("PATH", windows)

			err := CheckInstalled(tool + " --resume")
			var missing MissingToolError
			if !errors.As(err, &missing) {
				t.Fatalf("got %v, want the Windows install reported missing", err)
			}
			if missing.Binary != tool || missing.WindowsPath != path {
				t.Fatalf("missing = %+v, want binary %q at %q", missing, tool, path)
			}
			if !strings.Contains(err.Error(), "WSL") || !strings.Contains(err.Error(), path) {
				t.Fatalf("error = %q, want the Windows path and the distro named", err)
			}
			if !strings.Contains(err.Error(), "install it with") {
				t.Fatalf("error = %q, want the install command", err)
			}
		})
	}
}

// The Windows PATH is appended after the distro's own, so the ordinary
// case is a Linux install found first; a user who reorders PATH must
// still launch the one inside the distro.
func TestCheckInstalledUnderWSLAcceptsADistroInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	windows, _ := installBinary(t, "claude")
	distro, _ := installBinary(t, "claude")
	stubWSL(t, windows)
	separator := string(os.PathListSeparator)
	for _, order := range []string{distro + separator + windows, windows + separator + distro} {
		t.Setenv("PATH", order)
		if err := CheckInstalled("claude"); err != nil {
			t.Fatalf("PATH %q: %v", order, err)
		}
	}
}

// An empty PATH entry means the working directory, so a distro copy
// sitting there answers for a Windows hit earlier on PATH.
func TestCheckInstalledUnderWSLAcceptsADistroInstallInAnEmptyPathEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	windows, _ := installBinary(t, "claude")
	distro, _ := installBinary(t, "claude")
	stubWSL(t, windows)
	checks := ToolChecks{Dir: distro, Env: map[string]string{"PATH": windows + string(os.PathListSeparator)}}

	if err := checks.CheckInstalled("claude"); err != nil {
		t.Fatalf("a copy in the working directory should answer: %v", err)
	}
}

// Off WSL a Windows path is just a path, and the mount table is never
// consulted.
func TestCheckInstalledOutsideWSLKeepsTheFirstHit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	windows, _ := installBinary(t, "claude")
	originalWSL, originalMount := isWSL, onWindowsMount
	isWSL = func() bool { return false }
	onWindowsMount = func(string) (bool, error) {
		t.Fatal("the mount table has no bearing outside WSL")
		return false, nil
	}
	t.Cleanup(func() { isWSL, onWindowsMount = originalWSL, originalMount })
	t.Setenv("PATH", windows)

	testenv.Must(t, CheckInstalled("claude"))
}

// A command naming a path asked for that exact file, so a tool block
// pointed at a Windows drive launches what it names.
func TestCheckInstalledUnderWSLKeepsAnExplicitPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	windows, path := installBinary(t, "claude")
	stubWSL(t, windows)

	testenv.Must(t, CheckInstalled(path+" --resume"))
}

func TestCheckInstalledKeepsMountLookupErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	windows, _ := installBinary(t, "claude")
	originalWSL, originalMount := isWSL, onWindowsMount
	unreadable := errors.New("mountinfo: permission denied")
	isWSL = func() bool { return true }
	onWindowsMount = func(string) (bool, error) { return false, unreadable }
	t.Cleanup(func() { isWSL, onWindowsMount = originalWSL, originalMount })
	t.Setenv("PATH", windows)

	err := CheckInstalled("claude")
	if !errors.Is(err, unreadable) {
		t.Fatalf("got %v, want the mount lookup error", err)
	}
	var missing MissingToolError
	if errors.As(err, &missing) {
		t.Fatal("an unreadable mount table must not read as a missing tool")
	}
}

func TestToolChecksResolveSessionPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	manager, _ := installBinary(t, "manager-cli")
	t.Setenv("PATH", manager)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	testenv.Must(t, os.Mkdir(bin, 0o755))
	for _, path := range []string{filepath.Join(bin, "profile-cli"), filepath.Join(dir, "local-cli")} {
		testenv.Must(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755))
	}
	checks := ToolChecks{Dir: dir, Env: map[string]string{"PATH": "bin:"}}
	for _, command := range []string{"profile-cli --flag", "./bin/profile-cli", "local-cli"} {
		testenv.Must(t, checks.CheckInstalled(command))
	}
	var missing MissingToolError
	if err := checks.CheckInstalled("manager-cli"); !errors.As(err, &missing) || !missing.SessionPath {
		t.Fatalf("got %v, want a missing CLI on the session PATH", err)
	}
	checks.Env["PATH"] = ""
	testenv.Must(t, checks.CheckInstalled("local-cli"))
	if err := checks.CheckInstalled("manager-cli"); !errors.As(err, &missing) {
		t.Fatalf("empty PATH picked up the manager CLI: %v", err)
	}
	checks.Env = map[string]string{"OTHER": "value"}
	testenv.Must(t, checks.CheckInstalled("manager-cli"))
}

func TestLaunchChecksKeepErrDotForInheritedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	dir, _ := installBinary(t, "local-cli")
	t.Setenv("PATH", ".:/usr/bin:/bin")
	checks := ToolChecks{Dir: dir}
	if _, err := checks.CheckLaunch("local-cli", "1.0.0"); !errors.Is(err, exec.ErrDot) {
		t.Fatalf("got %v, want ErrDot before any version probe", err)
	}
	testenv.Must(t, checks.CheckInstalled("./local-cli"))
}

func TestToolChecksPreservePathTraversal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("builds a Unix PATH")
	}
	dir := t.TempDir()
	testenv.Must(t, os.Mkdir(filepath.Join(dir, "profile-bin"), 0o755))
	testenv.Must(t, os.WriteFile(filepath.Join(dir, "profile-bin", "tool"), []byte("#!/bin/sh\n"), 0o755))
	checks := ToolChecks{Dir: dir, Env: map[string]string{"PATH": "absent/../profile-bin"}}
	var missing MissingToolError
	if err := checks.CheckInstalled("tool"); !errors.As(err, &missing) {
		t.Fatalf("got %v, want the absent prefix to prevent traversal", err)
	}
	target := t.TempDir()
	testenv.Must(t, os.Mkdir(filepath.Join(target, "child"), 0o755))
	testenv.Must(t, os.Mkdir(filepath.Join(target, "profile-bin"), 0o755))
	testenv.Must(t, os.WriteFile(filepath.Join(target, "profile-bin", "tool"), []byte("#!/bin/sh\nprintf '%s\\n' '2.0.0'\n"), 0o755))
	testenv.Must(t, os.Symlink(filepath.Join(target, "child"), filepath.Join(dir, "link")))
	checks.Env["PATH"] = "link/../profile-bin"
	testenv.Must(t, checks.CheckVersion(Tool{Command: "tool", MinimumVersion: "2.0.0"}))
}
