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
	if got, err := checks.resolve("tool"); err != nil || got.Path != script || !got.Pin {
		t.Fatalf("got %+v, %v, want the PowerShell shim at %q", got, err, script)
	}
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
	if err != nil || got.Path != filepath.Join(dir, "tool.exe") || !got.Pin {
		t.Fatalf("got %+v, %v, want the profile's .exe", got, err)
	}
}
