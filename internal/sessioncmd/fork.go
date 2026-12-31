package sessioncmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/agentsession"
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/lifecyclehook"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
	"github.com/google/uuid"
)

// ForkOutcome is the durable result of a fork. Launched is set once the
// child session is committed, even when the launch then fails at labeling,
// so the row applies before the error reports. RecordedForkID is the fork
// the source's own store recorded once the fork keys landed; it survives a
// failed child launch so a retry reuses it instead of forking the source a
// second time.
type ForkOutcome struct {
	ChildID        string
	Launched       store.Session
	RecordedForkID string
	// Warning is a caveat on a fork that went through: the child started
	// without the agent-manager tools. It is not a launch failure, so it
	// must not open the retry dialog.
	Warning error
}

// inSourceWait bounds how long the tool may take to record the fork once the
// keys land.
const inSourceWait = 10 * time.Second

type Forker struct {
	Store     *store.Store
	Config    config.Config
	Driver    *tmux.Driver
	Lifecycle interface {
		Launch(LaunchRequest) (LaunchResult, error)
		ValidatePlacement(store.Session) error
	}
}

func (s Forker) Fork(sourceAtSubmit store.Session, name, childID, knownForkID string, pane PaneSize) (ForkOutcome, error) {
	return s.fork(sourceAtSubmit, name, childID, knownForkID, pane, "", "")
}

func (s Forker) fork(sourceAtSubmit store.Session, name, childID, knownForkID string, pane PaneSize, conversation, placement string) (ForkOutcome, error) {
	result := ForkOutcome{ChildID: childID}
	if result.ChildID == "" {
		result.ChildID = uuid.NewString()[:8]
	}
	release, err := s.Store.LockSessionRun(sourceAtSubmit.ID)
	if err != nil {
		return result, err
	}
	defer release()
	source, err := s.Store.Get(sourceAtSubmit.ID)
	if err != nil {
		return result, err
	}
	if err := s.Lifecycle.ValidatePlacement(source); err != nil {
		return result, err
	}
	if placement != "" && placement != forkPlacement(source) {
		return result, fmt.Errorf("%s changed placement; reopen the fork dialog", source.Name)
	}
	if (placement != "" || conversation != "") && conversation != source.AgentSessionID {
		return result, fmt.Errorf("%s changed conversations; reopen the fork dialog", source.Name)
	}
	// For a local dialog, the fork normally targets the
	// source the dialog confirmed. A restart while queued mints a new
	// launch, and forking it would open the replacement. A conversation
	// the agent switched to and reported keeps its launch, and the fork
	// branches from that one.
	switched := source.AgentSessionID != sourceAtSubmit.AgentSessionID
	if switched && source.AgentSessionID != "" && source.AgentLaunchedAt.Equal(sourceAtSubmit.AgentLaunchedAt) {
		sourceAtSubmit.AgentSessionID = source.AgentSessionID
		switched = false
	}
	if source.Tool != sourceAtSubmit.Tool ||
		source.Group != sourceAtSubmit.Group ||
		source.ParentID != sourceAtSubmit.ParentID ||
		!source.AgentLaunchedAt.Equal(sourceAtSubmit.AgentLaunchedAt) ||
		switched ||
		source.Cwd != sourceAtSubmit.Cwd ||
		source.WorktreeRepo != sourceAtSubmit.WorktreeRepo ||
		source.WorktreeBranch != sourceAtSubmit.WorktreeBranch {
		return result, fmt.Errorf("%s changed while the fork was in the queue; reopen the fork dialog", source.Name)
	}
	tool, err := ForkSource(s.Config, sourceAtSubmit)
	if err != nil {
		return result, err
	}
	if info, err := os.Stat(sourceAtSubmit.Cwd); err != nil || !info.IsDir() {
		return result, fmt.Errorf("working directory no longer exists: %s", sourceAtSubmit.Cwd)
	}
	started, err := launch.Of(s.Store, source, tool)
	if err != nil {
		return result, err
	}
	agentID := ""
	var baseCommand string
	chosen := tool.WithChoice(source.Choice)
	forkCommand := chosen.ForkCommand
	switch {
	case tool.ForkKeys != "":
		if knownForkID != "" {
			// A retry after a recorded fork: the keys already landed, and
			// typing them again would make the source fork a second time.
			known, err := tool.Forks(started, sourceAtSubmit.AgentSessionID, time.Time{})
			if err != nil {
				return result, fmt.Errorf("cannot read the forks %s recorded of %s: %w", source.Tool, source.Name, err)
			}
			if !slices.Contains(known, knownForkID) {
				return result, fmt.Errorf("the fork %s %s recorded is gone; fork again", knownForkID, source.Name)
			}
			agentID = knownForkID
			baseCommand = expandForkCommand(forkCommand, source.AgentSessionID, agentID, name, "")
		} else {
			earlier, err := tool.Forks(started, source.AgentSessionID, time.Time{})
			if err != nil {
				return result, fmt.Errorf("cannot read the forks %s recorded of %s: %w", source.Tool, source.Name, err)
			}
			since := time.Now()
			if err := s.typeForkKeys(source, tool.ForkKeys); err != nil {
				return result, err
			}
			for deadline := since.Add(inSourceWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
				if id, ok := newFork(tool, started, source.AgentSessionID, since, earlier); ok {
					agentID = id
					result.RecordedForkID = id
					baseCommand = expandForkCommand(forkCommand, source.AgentSessionID, id, name, "")
					break
				}
			}
			if agentID == "" {
				return result, &MayHaveReachedError{fmt.Errorf("%s did not record a fork of %s; the outcome is uncertain, inspect the source before trying again", source.Tool, source.Name)}
			}
		}
	default:
		switch {
		case !strings.Contains(tool.ForkCommand, "{new_id}"):
		case tool.Fork == nil:
			agentID = uuid.NewString()
		case knownForkID != "":
			// A retry after a recorded fork: the store already made the
			// copy, and asking again would fork the source a second time.
			agentID = knownForkID
		default:
			id, err := tool.Fork(started, source.AgentSessionID)
			if err != nil {
				return result, err
			}
			agentID = id
			result.RecordedForkID = id
		}
		sessionFile := ""
		if strings.Contains(tool.ForkCommand, "{session_file}") {
			resolved, err := tool.SessionFile(started, source.AgentSessionID)
			if err != nil {
				return result, err
			}
			sessionFile = resolved
		}
		baseCommand = expandForkCommand(forkCommand, source.AgentSessionID, agentID, name, sessionFile)
	}
	forked := store.Session{
		ID:             result.ChildID,
		Name:           name,
		Tool:           sourceAtSubmit.Tool,
		Cwd:            sourceAtSubmit.Cwd,
		Group:          sourceAtSubmit.Group,
		Status:         status.Starting,
		AgentSessionID: agentID,
		WorktreeRepo:   sourceAtSubmit.WorktreeRepo,
		WorktreeBranch: sourceAtSubmit.WorktreeBranch,
		Choice:         sourceAtSubmit.Choice,
		Environment:    sourceAtSubmit.Environment,
	}
	launched, err := s.Lifecycle.Launch(LaunchRequest{
		Session:     forked,
		Tool:        chosen,
		BaseCommand: baseCommand,
		Pane:        pane,
		Reason:      lifecyclehook.ReasonFork,
	})
	if err != nil {
		return result, err
	}
	result.Launched = launched.Session
	if launched.Warning != "" {
		result.Warning = errors.New(launched.Warning)
	}
	return result, launched.LabelError
}

// newFork is the fork of sourceID the CLI recorded at or after since that the
// earlier listing did not hold.
func newFork(tool config.CLI, launched agentsession.Launch, sourceID string, since time.Time, earlier []string) (string, bool) {
	forks, err := tool.Forks(launched, sourceID, since.Add(-agentsession.ClockSlack))
	if err != nil {
		return "", false
	}
	for _, id := range forks {
		if !slices.Contains(earlier, id) {
			return id, true
		}
	}
	return "", false
}

// ForkSource is the CLI a source forks with. A tool pane has no
// conversation to fork, so it is refused before any CLI field is named.
func ForkSource(cfg config.Config, source store.Session) (config.CLI, error) {
	if cfg.IsTool(source.Tool) {
		return config.CLI{}, fmt.Errorf("%s is a shell, not an agent - there is no conversation to fork", source.Name)
	}
	tool, ok := cfg.CLIs[source.Tool]
	if !ok {
		return config.CLI{}, fmt.Errorf("CLI %s is no longer configured", source.Tool)
	}
	return tool, validateForkSource(source.Tool, tool, source)
}

// validateForkSource refuses a source its CLI cannot fork, naming the piece
// the configuration is missing.
func validateForkSource(toolName string, tool config.CLI, source store.Session) error {
	if tool.ForkCommand == "" {
		return fmt.Errorf("CLI %s has no fork_command", toolName)
	}
	usesSessionFile := strings.Contains(tool.ForkCommand, "{session_file}")
	mintsFork := strings.Contains(tool.ForkCommand, "{new_id}") && tool.Fork != nil
	if !strings.Contains(tool.ForkCommand, "{id}") && !usesSessionFile && tool.ForkKeys == "" && !mintsFork {
		return fmt.Errorf("CLI %s fork_command must reference the source via {id} or {session_file}", toolName)
	}
	if usesSessionFile && tool.SessionFile == nil {
		return fmt.Errorf("CLI %s fork_command uses {session_file}, and its folder does not say where that file is", toolName)
	}
	if source.AgentSessionID == "" {
		return fmt.Errorf("%s has no captured conversation id", source.Name)
	}
	return nil
}

// expandForkCommand fills a tool's fork_command placeholders, quoting each value
// for the pane's shell.
func expandForkCommand(template, sourceID, newID, name, sessionFile string) string {
	return strings.NewReplacer(
		"{id}", tmux.ShellQuote(sourceID),
		"{new_id}", tmux.ShellQuote(newID),
		"{name}", tmux.ShellQuote(name),
		"{session_file}", tmux.ShellQuote(sessionFile),
	).Replace(template)
}

// typeForkKeys is called with the source run lock held, the same lock used
// by lifecycle operations and queued input delivery.
func (s Forker) typeForkKeys(source store.Session, keys string) error {
	running, err := AgentRunning(s.Driver, source.ID)
	if err != nil {
		return err
	}
	if !running {
		return fmt.Errorf("%s is not running; revive it to fork", source.Name)
	}
	switch source.Status {
	case status.Idle, status.Finished, status.Waiting:
	default:
		return fmt.Errorf("%s is busy; fork it once it rests", source.Name)
	}
	engine, err := status.NewEngine(s.Config)
	if err != nil {
		return err
	}
	pane, _, caretY, err := s.Driver.CaretFrame(source.ID)
	if err != nil {
		return fmt.Errorf("read the composer in %s: %w", source.Name, err)
	}
	if engine.TypingHold(source.Tool, engine.Plain(source.Tool, pane)) != "" {
		return fmt.Errorf("%s is waiting on a prompt; answer it before forking", source.Name)
	}
	if status.ComposerHoldsDraft(engine, source.Tool, pane, caretY) {
		return fmt.Errorf("%s has text typed at its prompt; clear it before forking", source.Name)
	}
	sent, err := s.Driver.SendTextResult(source.ID, keys)
	if err != nil && sent.PasteMayHaveStarted() {
		return &MayHaveReachedError{fmt.Errorf("fork key delivery outcome is uncertain; inspect the source before trying again: %w", err)}
	}
	return err
}

// forkPlacement records the stored launch directory, which may differ from
// the current pane directory shown in a snapshot.
func forkPlacement(source store.Session) string {
	placement, _ := json.Marshal([]string{
		source.Tool, source.Group, source.ParentID, source.Cwd,
		source.WorktreeRepo, source.WorktreeBranch, source.AgentLaunchedAt.UTC().Format(time.RFC3339Nano),
	})
	return string(placement)
}

// Fork runs the user's fork dialog on the host that owns the source.
func (s *Sessions) Fork(caller, sourceID, conversation, placement, name string) (Session, error) {
	if caller != "" {
		return Session{}, errors.New("fork is for the user's fork dialog")
	}
	name = strings.ReplaceAll(strings.TrimSpace(name), "/", "-")
	if name == "" {
		return Session{}, errors.New("name cannot be empty")
	}
	r, err := s.open()
	if err != nil {
		return Session{}, err
	}
	defer r.Close()
	source, err := r.agent(sourceID)
	if err != nil {
		return Session{}, err
	}
	lifecycle, err := s.lifecycle(r, nil)
	if err != nil {
		return Session{}, err
	}
	forker := Forker{Store: r.store, Config: r.cfg, Driver: r.driver, Lifecycle: lifecycle}
	result, err := forker.fork(source, name, "", "", PaneSize{}, conversation, placement)
	if result.Launched.ID == "" {
		if err != nil && result.RecordedForkID != "" {
			err = &MayHaveReachedError{fmt.Errorf("the CLI recorded fork %s but opening it failed: %w", result.RecordedForkID, err)}
		}
		return Session{}, err
	}
	row := r.sessionInfo(result.Launched, true, false)
	if warning := errors.Join(err, result.Warning); warning != nil {
		row.Warning = warning.Error()
	}
	return row, nil
}
