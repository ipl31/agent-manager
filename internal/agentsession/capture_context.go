package agentsession

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/store"
)

func (session Launch) CaptureContext(sessionStore string) *store.CaptureContext {
	env := session.Env
	capture := &store.CaptureContext{Store: sessionStore, Cwd: session.Cwd}
	var path string
	switch sessionStore {
	case "codex":
		path = codexRoot(env)
	case "gemini":
		path = geminiRoot(env)
	case "hermes":
		path = hermesStateDB(session.Cwd, env, session.Profile)
	case "command-code":
		path = commandCodeRoot(env)
	case "muse":
		path = museRoot(env)
	case "antigravity":
		path = antigravityRoot(env)
	case "omp":
		path = ompRoot(env)
	case "cursor":
		path = cursorConfigDir(env)
	case "opencode", "kiro":
		cliEnv := Env{}
		capture.Env = cliEnv
		for _, key := range []string{"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "PATH"} {
			cliEnv.remember(env, key)
		}
		if sessionStore == "opencode" {
			for _, key := range []string{"OPENCODE_DB", "OPENCODE_DISABLE_CHANNEL_DB", "OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR"} {
				cliEnv.remember(env, key)
			}
		} else {
			path = kiroStoreHome(env)
			cliEnv.remember(env, "KIRO_HOME")
		}
	default:
		return nil
	}
	capture.Path = launchPath(session.Cwd, path)
	return capture
}

func (env Env) remember(source Env, key string) {
	value, ok := source.lookup(key)
	if !ok {
		value = unsetEnv
	}
	env[key] = value
}

// IdentifyCLIStore asks OpenCode for the effective database without relying
// on its private layout. When a CLI's store cannot be identified, the poller
// keeps the shared-directory guard.
func IdentifyCLIStore(capture *store.CaptureContext, env Env) {
	if capture.Store != "opencode" {
		return
	}
	path := openCodeStorePath(capture.Cwd, env)
	if path == "" {
		capture.Unavailable = true
		return
	}
	capture.Path = path
	// A launcher may assign OPENCODE_DB through another path variable.
	// Retain aliases of the discovered path without saving arbitrary secrets.
	settings := env.environ()
	if settings == nil {
		settings = os.Environ()
	}
	for _, setting := range settings {
		name, value, ok := strings.Cut(setting, "=")
		if ok && value == path {
			capture.Env[envName(name)] = value
		}
	}
	capture.Env["OPENCODE_DB"] = path
}

func openCodeStorePath(cwd string, env Env) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := env.command(ctx, "opencode", "debug", "paths", "db")
	cmd.Dir = cwd
	if out, err := cmd.Output(); err == nil {
		if path := strings.TrimSpace(string(out)); filepath.IsAbs(path) {
			return path
		}
	}
	return ""
}

func (session Launch) captureContextFor(sessionStore string) *store.CaptureContext {
	if session.Capture == nil {
		return session.CaptureContext(sessionStore)
	}
	capture := session.Capture
	if capture.Unavailable {
		return nil
	}
	if capture.Store == "opencode" && capture.Path != "" {
		pinned := *capture
		pinned.Env = make(Env, len(capture.Env)+1)
		maps.Copy(pinned.Env, capture.Env)
		pinned.Env["OPENCODE_DB"] = capture.Path
		path := openCodeStorePath(session.Cwd, pinned.Env)
		if path == "" || !SameStore(path, capture.Path) {
			return nil
		}
		return &pinned
	}
	return capture
}

func launchPath(cwd, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(cwd, path)
}

// StoreIdentity normalizes aliases after the store has had a chance to be
// created. On Windows paths to the same store can differ only in case.
func StoreIdentity(path string) string {
	if path == "" {
		return ""
	}
	path = resolvePath(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// SameStore includes aliases on case-insensitive volumes and existing hard
// links, which path cleaning alone cannot identify.
func SameStore(a, b string) bool {
	if StoreIdentity(a) == StoreIdentity(b) {
		return true
	}
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}
