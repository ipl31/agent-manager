//go:build windows

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func touch(t *testing.T, path string) {
	t.Helper()
	testenv.Must(t, os.WriteFile(path, []byte("@echo off\n"), 0o644))
}

func resolveTo(t *testing.T, path string) {
	t.Helper()
	orig := lookPath
	lookPath = func(string) (string, error) { return path, nil }
	t.Cleanup(func() { lookPath = orig })
}

// cmd.exe parses the arguments of a batch file again, and PowerShell's
// escaped quote ends an argument there, so a .cmd or .bat with no .ps1
// beside it cannot take a prompt holding a double quote whole.
func TestCheckInstalledRefusesABatchFileAlone(t *testing.T) {
	for _, ext := range []string{".cmd", ".bat", ".CMD"} {
		shim := filepath.Join(t.TempDir(), "tool"+ext)
		touch(t, shim)
		resolveTo(t, shim)
		err := CheckInstalled("tool --flag")
		if err == nil || !strings.Contains(err.Error(), "batch file") || !strings.Contains(err.Error(), shim) {
			t.Fatalf("%s: got %v", ext, err)
		}
	}
}

// npm installs a .ps1 beside every .cmd, and PowerShell runs the script
// for a command naming no extension; one naming the .cmd runs the .cmd.
func TestCheckInstalledTrustsThePS1BesideABatchFile(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "tool.cmd")
	touch(t, shim)
	touch(t, filepath.Join(dir, "tool.ps1"))
	resolveTo(t, shim)
	for _, command := range []string{"tool", filepath.ToSlash(filepath.Join(dir, "tool"))} {
		if err := CheckInstalled(command + " --flag"); err != nil {
			t.Fatalf("%s with a .ps1 beside the .cmd: %v", command, err)
		}
	}
	for _, command := range []string{"tool.cmd", shim, filepath.ToSlash(shim)} {
		if err := CheckInstalled(command + " --flag"); err == nil {
			t.Fatalf("%s names the .cmd, which runs instead of the .ps1", command)
		}
	}
}

func TestCheckInstalledAcceptsAnExe(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "tool.exe")
	touch(t, exe)
	resolveTo(t, exe)
	if err := CheckInstalled("tool --flag"); err != nil {
		t.Fatalf("exe: %v", err)
	}
}

func TestToolChecksUseWindowsSessionPathAndShims(t *testing.T) {
	manager, dir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", manager)
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	touch(t, filepath.Join(manager, "tool.exe"))
	touch(t, filepath.Join(dir, "tool.cmd"))
	touch(t, filepath.Join(dir, "standalone.exe"))
	checks := ToolChecks{Dir: dir, Env: map[string]string{"Path": "."}}
	if err := checks.CheckInstalled("tool"); err == nil || !strings.Contains(err.Error(), "batch file") {
		t.Fatalf("got %v, want the session's batch file refused", err)
	}
	script := filepath.Join(dir, "tool.ps1")
	touch(t, script)
	got, err := checks.resolve("tool")
	testenv.Must(t, err)
	assertToolFile(t, got, script, true)
	if err := checks.CheckInstalled("tool.cmd"); err == nil || !strings.Contains(err.Error(), "batch file") {
		t.Fatalf("got %v, want the explicit batch file refused", err)
	}
	testenv.Must(t, checks.CheckInstalled("standalone"))
}

func TestToolChecksUseEffectivePATHEXTPriority(t *testing.T) {
	dir := t.TempDir()
	touch(t, filepath.Join(dir, "tool.exe"))
	touch(t, filepath.Join(dir, "tool.cmd"))
	t.Setenv("PATHEXT", ".EXE;.CMD")
	checks := ToolChecks{Dir: dir, Env: map[string]string{"PATH": dir, "PathExt": ".CMD;.EXE"}}
	if err := checks.CheckInstalled("tool"); err == nil || !strings.Contains(err.Error(), "batch file") {
		t.Fatalf("got %v, want the profile's first extension refused", err)
	}
	t.Setenv("PATHEXT", ".CMD;.EXE")
	checks.Env["PathExt"] = ".EXE;.CMD"
	got, err := checks.CheckLaunch("tool", "")
	testenv.Must(t, err)
	assertToolFile(t, got, filepath.Join(dir, "tool.exe"), true)
}

func assertToolFile(t *testing.T, got ToolExecutable, want string, pin bool) {
	t.Helper()
	actual, err := os.Stat(got.Path)
	testenv.Must(t, err)
	expected, err := os.Stat(want)
	testenv.Must(t, err)
	if !os.SameFile(actual, expected) {
		t.Errorf("selected %q, want the file at %q", got.Path, want)
	}
	if got.Pin != pin {
		t.Errorf("Pin = %t, want %t", got.Pin, pin)
	}
}

func TestToolChecksPreferPowerShellScriptToExe(t *testing.T) {
	dir := t.TempDir()
	shim, exe := filepath.Join(dir, "pi.ps1"), filepath.Join(dir, "pi.exe")
	touch(t, shim)
	touch(t, exe)
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE;.CMD")
	for _, profile := range []bool{false, true} {
		checks := ToolChecks{Dir: dir}
		if profile {
			checks.Env = map[string]string{"PATH": "."}
		}
		got, err := checks.CheckLaunch("pi", "")
		testenv.Must(t, err)
		assertToolFile(t, got, shim, profile)
		got, err = checks.CheckLaunch("pi.exe", "")
		testenv.Must(t, err)
		assertToolFile(t, got, exe, profile)
	}
}

func TestToolChecksResolveDriveRootedPathOnSessionVolume(t *testing.T) {
	root := t.TempDir()
	dir, bin := filepath.Join(root, "work"), filepath.Join(root, "tools")
	testenv.Must(t, os.Mkdir(dir, 0o755))
	testenv.Must(t, os.Mkdir(bin, 0o755))
	exe := filepath.Join(bin, "pi.exe")
	touch(t, exe)
	rooted := strings.TrimPrefix(bin, filepath.VolumeName(bin))
	t.Setenv("PATH", rooted)
	for _, profile := range []bool{false, true} {
		checks := ToolChecks{Dir: dir}
		if profile {
			checks.Env = map[string]string{"PATH": rooted}
		}
		got, err := checks.CheckLaunch("pi", "")
		testenv.Must(t, err)
		assertToolFile(t, got, exe, profile)
	}
}
