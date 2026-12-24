package config

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/YoanWai/agent-manager/internal/deps"
	"github.com/YoanWai/agent-manager/internal/pwsh"
	"github.com/YoanWai/agent-manager/internal/update"
)

type OutdatedToolError struct {
	Binary            string
	Installed         string
	Minimum           string
	ManagedExternally bool
	SessionPath       bool
}

func (e OutdatedToolError) Error() string {
	head := e.Binary + " " + e.Installed + " is older than " + e.Minimum + ", the oldest version agent-manager supports."
	if command := deps.Command(e.Binary); command != "" && !e.ManagedExternally {
		return head + " Update it with: " + command
	}
	return head + " Update it the way you installed it."
}

var versionNumber = regexp.MustCompile(`\d+\.\d+\.\d+`)

// readVersionOutput gives the probe ten seconds, and a second more for a
// child the CLI leaves holding stdout, so one stuck CLI cannot hold the
// probe lock and every spawn with it.
var readVersionOutput = func(path string, dir string, env []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd, err := ToolCommand(ctx, path, "--version")
	if err != nil {
		return nil, err
	}
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), env...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		return out, nil
	}
	return out, err
}

// ToolCommand invokes a resolved CLI, including PowerShell shims on Windows.
func ToolCommand(ctx context.Context, path string, args ...string) (*exec.Cmd, error) {
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(path), ".ps1") {
		shell, err := pwsh.Path()
		if err != nil {
			return nil, err
		}
		return exec.CommandContext(ctx, shell, append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path}, args...)...), nil
	}
	return exec.CommandContext(ctx, path, args...), nil
}

type versionProbe struct {
	stamp   string
	dir     string
	env     [sha256.Size]byte
	version string
}

// Keep the last probe per executable. A shim may report a different version
// when its environment or working directory changes.
var probedVersions = map[string]versionProbe{}
var versionProbeMu sync.Mutex

// CheckVersion refuses a tool whose installed CLI is older than its
// MinimumVersion. A CLI this machine cannot run is the install error, so
// the probe never reads a Windows copy on WSL as an old Linux build.
func CheckVersion(tool Tool) error {
	return (ToolChecks{}).CheckVersion(tool)
}

func (c ToolChecks) CheckVersion(tool Tool) error {
	if tool.MinimumVersion == "" {
		return nil
	}
	_, err := c.CheckLaunch(tool.Command, tool.MinimumVersion)
	return err
}

// CheckLaunch checks the executable the pane will run and probes that same
// file when a minimum version is configured.
func (c ToolChecks) CheckLaunch(command, minimum string) (ToolExecutable, error) {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return ToolExecutable{}, nil
	}
	binary := fields[0]
	executable, err := c.resolve(binary)
	if err != nil || minimum == "" {
		return executable, err
	}
	installed, resolved, err := c.installedVersion(binary, executable.Path)
	if err != nil {
		return ToolExecutable{}, err
	}
	if update.VersionWithin(installed, minimum, "") {
		return executable, nil
	}
	_, overridden := c.getenv("PATH")
	return ToolExecutable{}, OutdatedToolError{SessionPath: overridden, Binary: binary, Installed: installed, Minimum: minimum,
		ManagedExternally: strings.HasPrefix(filepath.ToSlash(resolved), "/nix/store/")}
}

// installedVersion asks each build once: an upgrade replaces the file or
// the link to it, which changes the stamp. It also names the file the
// probe ran, so the caller reads the same installation it measured.
func (c ToolChecks) installedVersion(binary, path string) (version, resolved string, err error) {
	versionProbeMu.Lock()
	defer versionProbeMu.Unlock()
	resolved, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", "", err
	}
	var env []string
	for _, key := range slices.Sorted(maps.Keys(c.Env)) {
		env = append(env, key+"="+c.Env[key])
	}
	probe := versionProbe{
		stamp: fmt.Sprintf("%s@%d@%d", resolved, info.ModTime().UnixNano(), info.Size()),
		dir:   c.Dir,
		env:   sha256.Sum256([]byte(strings.Join(append(os.Environ(), env...), "\x00"))),
	}
	if previous, ok := probedVersions[path]; ok && previous.stamp == probe.stamp && previous.dir == probe.dir && previous.env == probe.env {
		return previous.version, resolved, nil
	}
	out, err := readVersionOutput(path, c.Dir, env)
	if err != nil {
		return "", "", fmt.Errorf("%s --version: %w", binary, err)
	}
	version = versionNumber.FindString(string(out))
	if version == "" {
		return "", "", fmt.Errorf("%s --version printed %q, which names no version", binary, strings.TrimSpace(string(out)))
	}
	probe.version = version
	probedVersions[path] = probe
	return version, resolved, nil
}
