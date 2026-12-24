package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/YoanWai/agent-manager/internal/deps"
	"github.com/YoanWai/agent-manager/internal/wsl"
)

var (
	lookPath       = exec.LookPath
	isWSL          = wsl.Detect
	onWindowsMount = wsl.OnWindowsMount
)

type MissingToolError struct {
	Binary string
	// WindowsPath is set when the only copy on PATH is a Windows install
	// reached through WSL interop, which the distro cannot run as itself.
	WindowsPath string
	SessionPath bool
}

func (e MissingToolError) Error() string {
	if e.WindowsPath != "" {
		return e.Binary + " is installed on Windows (" + e.WindowsPath + "), not in this WSL distro; " + deps.Hint(e.Binary)
	}
	if e.SessionPath {
		return e.Binary + " was not found on the session's PATH; " + deps.Hint(e.Binary)
	}
	return e.Binary + " is not installed; " + deps.Hint(e.Binary)
}

// ToolChecks resolves launch commands with the session's environment overrides
// and working directory. Its zero value checks the manager's environment.
type ToolChecks struct {
	Dir string
	Env map[string]string
}

func CheckInstalled(command string) error {
	return (ToolChecks{}).CheckInstalled(command)
}

func (c ToolChecks) CheckInstalled(command string) error {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return nil
	}
	_, err := c.resolve(fields[0])
	return err
}

func (c ToolChecks) getenv(key string) (string, bool) {
	if value, ok := c.Env[key]; ok {
		return value, true
	}
	if runtime.GOOS == "windows" {
		for name, value := range c.Env {
			if strings.EqualFold(name, key) {
				return value, true
			}
		}
	}
	return os.Getenv(key), false
}

func (c ToolChecks) pathDirs() []string {
	path, overridden := c.getenv("PATH")
	if path == "" && overridden && runtime.GOOS != "windows" {
		return []string{"."}
	}
	return filepath.SplitList(path)
}

func (c ToolChecks) resolve(binary string) (string, error) {
	_, overridden := c.getenv("PATH")
	explicit := filepath.Base(binary) != binary
	var path string
	var err error
	switch {
	case c.Dir == "" && !overridden:
		path, err = lookPath(binary)
	case explicit:
		path, err = c.lookupAt(binary)
	default:
		path, err = c.searchPath(binary, false)
	}
	if err != nil {
		if !errors.Is(err, exec.ErrNotFound) && (!explicit || !errors.Is(err, os.ErrNotExist)) {
			return "", err
		}
		return "", MissingToolError{Binary: binary, SessionPath: overridden}
	}
	if explicit {
		return runnableTool(binary, path)
	}
	windows, err := onWindowsInterop(path)
	if err != nil {
		return "", err
	}
	if windows {
		// A Windows hit can hide a distro copy later on the same PATH.
		distro, err := c.searchPath(binary, true)
		if errors.Is(err, exec.ErrNotFound) {
			return "", MissingToolError{Binary: binary, WindowsPath: path, SessionPath: overridden}
		}
		if err != nil {
			return "", err
		}
		path = distro
	}
	return runnableTool(binary, path)
}

func (c ToolChecks) lookupAt(path string) (string, error) {
	if !filepath.IsAbs(path) {
		var err error
		path, err = filepath.Abs(filepath.Join(c.Dir, path))
		if err != nil {
			return "", err
		}
	}
	return lookupToolFile(path)
}

func (c ToolChecks) searchPath(binary string, distroOnly bool) (string, error) {
	for _, dir := range c.pathDirs() {
		if dir == "" && runtime.GOOS == "windows" {
			continue
		}
		hit, err := c.lookupAt(filepath.Join(dir, binary))
		if err != nil {
			continue
		}
		if distroOnly {
			windows, err := onWindowsInterop(hit)
			if err != nil {
				return "", err
			}
			if windows {
				continue
			}
		}
		return hit, nil
	}
	return "", exec.ErrNotFound
}

// onWindowsInterop reports whether a PATH hit is a Windows install the
// distro reaches through interop. Running it from a pane starts a Windows
// process, or dies for want of the Linux runtime the launcher expects, so
// it is not the agent CLI this distro can run.
func onWindowsInterop(path string) (bool, error) {
	if !isWSL() {
		return false, nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, err
	}
	return onWindowsMount(resolved)
}
