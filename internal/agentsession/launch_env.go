package agentsession

import (
	"os"
	"runtime"
	"strings"
)

// ProcessEnv reconstructs an environment read from a process without
// inheriting variables from the manager that were absent from that process.
func ProcessEnv(settings []string) Env {
	env := Env{}
	for _, setting := range os.Environ() {
		key, _, _ := strings.Cut(setting, "=")
		env[envName(key)] = unsetEnv
	}
	for _, setting := range settings {
		if key, value, ok := strings.Cut(setting, "="); ok && key != "" {
			env[envName(key)] = value
		}
	}
	return env
}

func envName(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

func (env Env) Overlay(values map[string]string) Env {
	for key, value := range values {
		env[envName(key)] = value
	}
	return env
}
