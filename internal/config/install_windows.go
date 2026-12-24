//go:build windows

package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// runnableTool refuses a .cmd or .bat: cmd.exe reparses its arguments, so
// a prompt holding `"` runs as commands. PowerShell prefers a .ps1 beside it,
// the pair npm installs, for a command that names no extension.
func runnableTool(binary, path string) (string, error) {
	ext := filepath.Ext(path)
	switch strings.ToLower(ext) {
	case ".cmd", ".bat":
	default:
		return path, nil
	}
	if filepath.Ext(binary) == "" {
		if script, err := lookupRegularFile(strings.TrimSuffix(path, ext) + ".ps1"); err == nil {
			return script, nil
		}
	}
	return "", fmt.Errorf("%s is a batch file, which cannot take a prompt holding \" safely; point the tool's command at its .exe or .ps1", path)
}

func (c ToolChecks) lookupToolFile(path string) (string, error) {
	if filepath.Ext(path) == "" {
		// PowerShell considers scripts before the native extensions in PATHEXT.
		if hit, err := lookupRegularFile(path + ".ps1"); err == nil {
			return hit, nil
		}
	} else if hit, err := lookupRegularFile(path); err == nil {
		return hit, nil
	}
	pathExt, _ := c.getenv("PATHEXT")
	if pathExt == "" {
		pathExt = ".COM;.EXE;.BAT;.CMD"
	}
	for ext := range strings.SplitSeq(pathExt, ";") {
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if hit, err := lookupRegularFile(path + ext); err == nil {
			return hit, nil
		}
	}
	return "", exec.ErrNotFound
}

func lookupRegularFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", os.ErrPermission
	}
	return path, nil
}
