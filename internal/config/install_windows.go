//go:build windows

package config

import (
	"fmt"
	"os"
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
		if script, err := lookupPS1(strings.TrimSuffix(path, ext) + ".ps1"); err == nil {
			return script, nil
		}
	}
	return "", fmt.Errorf("%s is a batch file, which cannot take a prompt holding \" safely; point the tool's command at its .exe or .ps1", path)
}

func lookupToolFile(path string) (string, error) {
	hit, err := lookPath(path)
	if err == nil || filepath.Ext(path) != "" {
		return hit, err
	}
	if script, scriptErr := lookupPS1(path + ".ps1"); scriptErr == nil {
		return script, nil
	}
	return "", err
}

func lookupPS1(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", os.ErrPermission
	}
	return path, nil
}
