// Package launch assembles the shell command and environment a managed
// session starts with. The TUI and the MCP session tools both spawn
// sessions, from different processes, and a session spawned either way
// must carry the same prompt handling, session-id flags, hook wiring and
// MCP registration.
package launch

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/mcpreg"
	"github.com/YoanWai/agent-manager/internal/sessionreport"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
	"github.com/google/uuid"
)

// ManagerMessagePrefix fits on the echo's first line even in a narrow pane.
const ManagerMessagePrefix = "[agent-manager] "

// LegacyTaskNamingOpening identifies task-first directives sent before the marker.
const LegacyTaskNamingOpening = "Identify the whole task from the user's request,"

// TaskNamingGuidance is shared by the launch notes and the MCP naming tools.
const TaskNamingGuidance = LegacyTaskNamingOpening + ` conversation context and project instructions. For an issue or PR that is the task, read its title and any author metadata the naming convention needs. Follow explicit project naming instructions first. Choose a short kebab-case name for the requested action and affected feature or problem, keeping a verified issue or PR number and author when the convention calls for them. Use existing names as examples of structure only. Never guess missing task details.`

const RenameTiming = `Keep the placeholder until the first concrete task. A greeting, empty launch or housekeeping slash command is not a task. Rename once when you have enough context. Keep user-provided names and established task names unless the user explicitly asks for a rename.`

const NamingExamples = ` Use the group hierarchy for context and prefer examples from your own group, then its ancestors. If more examples would help, use list_sessions or agent-manager sessions once for same-project names only when your coordination mode permits it (in on-request mode, only if the user asks). Use names and group metadata only. Proceed from the task even without examples.`

const renameAction = ` Use the MCP rename tool or run agent-manager rename "<name>" in your shell.`

const deferredRenameDirective = TaskNamingGuidance + " " + RenameTiming + NamingExamples + renameAction
const renameDirective = deferredRenameDirective + " Then do the task:"

const RenameDirective = ManagerMessagePrefix + renameDirective
const DeferredRenameDirective = ManagerMessagePrefix + deferredRenameDirective

const hierarchyPrefix = "Project groups (outermost first): "

// NamingContext collects local examples from the session's own group and
// its ancestors without asking the agent to list other sessions.
func NamingContext(st *store.Store, group string, autoNamed bool) string {
	if !autoNamed || group == "" {
		return ""
	}
	parts := strings.Split(group, "/")
	groups := make([]string, len(parts))
	levels := make(map[string]int, len(parts))
	for i, part := range parts {
		groups[i] = strconv.Quote(part)
		levels[strings.Join(parts[:i+1], "/")] = i
	}
	// A failed lookup still leaves the hierarchy usable.
	sessions, _ := st.ListSessions(false)
	examples := make([][]string, len(parts))
	for _, session := range sessions {
		level, ok := levels[session.Group]
		if !ok || session.Tool == "terminal" || looksGenerated(session) {
			continue
		}
		examples[level] = append(examples[level], strconv.Quote(session.Name))
	}
	// Reserve a complete example per level before giving the nearest peers
	// the rest of the budget. Shortest examples leave room for more levels.
	budget := 4096
	selected := make([][]string, len(parts))
	for i, peers := range examples {
		if len(peers) == 0 {
			continue
		}
		example := slices.MinFunc(peers, func(a, b string) int { return len(a) - len(b) })
		if cost := len(example) + len(" ()"); cost <= budget {
			selected[i] = append(selected[i], example)
			budget -= cost
			index := slices.Index(peers, example)
			examples[i] = slices.Delete(peers, index, index+1)
		}
	}
	for i := len(groups) - 1; i >= 0; i-- {
		if len(selected[i]) == 0 {
			continue
		}
		for _, example := range examples[i] {
			if cost := len(example) + len(", "); cost <= budget {
				selected[i] = append(selected[i], example)
				budget -= cost
			}
		}
		groups[i] += " (" + strings.Join(selected[i], ", ") + ")"
	}
	return "\n" + hierarchyPrefix + strings.Join(groups, " > ")
}

// The UI makes its placeholder before the session ID exists. Both spawn
// paths use four hex digits, with a time-of-day fallback in the UI.
func looksGenerated(session store.Session) bool {
	suffix, ok := strings.CutPrefix(session.Name, session.Tool+"-")
	if !ok {
		return false
	}
	switch len(suffix) {
	case 4:
		_, err := strconv.ParseUint(suffix, 16, 16)
		return err == nil
	case 6:
		_, err := strconv.ParseUint(suffix, 10, 32)
		return err == nil
	default:
		return false
	}
}

// RenameAvailableNote tells a custom-named session that rename exists for
// later use without asking it to rename now.
const RenameAvailableNote = ManagerMessagePrefix + renameAvailableNote

const renameAvailableNote = `This session is already named. You can rename it later with agent-manager rename "<name>" only if the user asks. Do not rename it now. Then do the task:`

// The coordination notes point a session at the subcommands, in the mode
// the user picked. Only tools whose agent has no MCP client get one; the
// rest hear the same from the MCP server's instructions.
const ProactiveCoordinationNote = ManagerMessagePrefix + proactiveCoordinationNote

const proactiveCoordinationNote = `Other agent sessions may be running beside you in Agent Manager. In proactive mode you may list them on your own. Run "agent-manager help" in your shell for the subcommands that list them, message them, share a task list and reserve the files you are about to edit.`

const OnRequestCoordinationNote = ManagerMessagePrefix + onRequestCoordinationNote

const onRequestCoordinationNote = `Other agent sessions may be running beside you in Agent Manager. Work with them only when the user asks: on your own, do not list, message, spawn or wait on sessions, or claim tasks from the shared list. When the user does ask, run "agent-manager help" in your shell for the subcommands.`

func coordinationNote(toolName string, tool config.Tool, proactive bool) string {
	if mcpreg.Style(toolName, tool.MCP) != mcpreg.StyleNone {
		return ""
	}
	if proactive {
		return ProactiveCoordinationNote
	}
	return OnRequestCoordinationNote
}

// DirectiveEmbeddable reports whether a launch note can ride the
// session's first prompt; otherwise auto-named sessions get the rename
// directive later as its own message.
func DirectiveEmbeddable(prompt string) bool {
	return prompt != "" && !opensWithSlashCommand(prompt)
}

// opensWithSlashCommand separates a prompt the agent reads as a command,
// which has to open the message, from one that merely starts with an
// absolute path, as a prompt led by a pasted image does. A command name
// is a single segment; a path carries further separators.
func opensWithSlashCommand(prompt string) bool {
	if !strings.HasPrefix(prompt, "/") {
		return false
	}
	name := strings.TrimPrefix(prompt, "/")
	name, _, _ = strings.Cut(name, " ")
	name, _, _ = strings.Cut(name, "\n")
	return name != "" && !strings.Contains(name, "/")
}

// Prompt prepends the short agent notes a first prompt can carry: auto-named
// sessions learn when to rename, custom-named sessions only learn that rename is
// available later, and a session without MCP tools learns where the rest of
// the workspace is. The coordination note leads because both rename notes
// end by handing over to the task.
func Prompt(note, prompt string, autoNamed bool, namingContext string) string {
	if !DirectiveEmbeddable(prompt) {
		return prompt
	}
	directive := RenameAvailableNote
	if autoNamed {
		directive = RenameDirective + namingContext
	}
	return withCoordinationNote(note, directive) + "\n\n" + prompt
}

func withCoordinationNote(note, message string) string {
	if note != "" {
		return note + "\n\n" + message
	}
	return message
}

// WithPrompt appends the first prompt to a tool's command, using the
// tool's prompt flag when it has one. Tools that take their prompt as
// typed input instead keep the bare command.
func WithPrompt(tool config.Tool, command, prompt string) string {
	if prompt == "" || tool.PromptMode == "send" {
		return command
	}
	if tool.PromptFlag != "" {
		return command + " " + tool.PromptFlag + " " + tmux.ShellQuote(prompt)
	}
	return command + " " + tmux.ShellQuote(prompt)
}

// Plan is everything a spawn needs beyond the store row: the command to
// run, the inputs the poller types in once the agent is up, and the
// conversation id a later revive resumes.
type Plan struct {
	Command        string
	PendingInputs  []string
	AgentSessionID string
	// LaunchPrompt is the prompt the command line carries, which the agent
	// clears its composer to pick up. Input delivered before then goes with
	// it, so the poller waits for this text to reach the pane. A tool typed
	// into takes its prompt as pending input instead, leaving nothing to
	// wait behind.
	LaunchPrompt string
}

// Assemble resolves a session's first prompt into a launch plan. A prompt
// rides the command line when the tool takes one, and is typed into the
// pane when the tool's prompt mode is "send". Tools that accept a chosen
// session id launch with one, so a later revive resumes this exact
// conversation rather than the directory's most recent one; tools without
// the flag mint their own id, captured after launch by the poller.
func Assemble(toolName string, tool config.Tool, rawPrompt string, autoNamed, proactive bool, namingContext string) Plan {
	note := coordinationNote(toolName, tool, proactive)
	prompt := Prompt(note, rawPrompt, autoNamed, namingContext)
	plan := Plan{Command: WithPrompt(tool, tool.Command, prompt)}
	if tool.PromptMode != "send" {
		plan.LaunchPrompt = prompt
	}
	if tool.PromptMode == "send" && prompt != "" {
		plan.PendingInputs = append(plan.PendingInputs, prompt)
	}
	plan.PendingInputs = append(plan.PendingInputs, notesAfter(rawPrompt, note, autoNamed, namingContext)...)
	if tool.SessionIDFlag != "" {
		plan.AgentSessionID = uuid.NewString()
		plan.Command += " " + tool.SessionIDFlag + " " + plan.AgentSessionID
	}
	return plan
}

// AssembleResume opens conversation resumeID and types any prompt in once it is up.
func AssembleResume(toolName string, tool config.Tool, rawPrompt, resumeID string, autoNamed, proactive bool, namingContext string) Plan {
	plan := Plan{Command: ReviveCommand(tool, resumeID), AgentSessionID: resumeID}
	if rawPrompt == "" {
		return plan
	}
	note := coordinationNote(toolName, tool, proactive)
	plan.PendingInputs = append([]string{Prompt(note, rawPrompt, autoNamed, namingContext)}, notesAfter(rawPrompt, note, autoNamed, namingContext)...)
	return plan
}

// notesAfter queues the notes a prompt led by a slash command cannot carry.
func notesAfter(rawPrompt, note string, autoNamed bool, namingContext string) []string {
	if DirectiveEmbeddable(rawPrompt) {
		return nil
	}
	if autoNamed {
		return []string{withCoordinationNote(note, DeferredRenameDirective+namingContext)}
	}
	if note != "" {
		return []string{note}
	}
	return nil
}

// ReviveCommand is the base command a dead session comes back on. When
// its own conversation id was captured, it resumes that exact
// conversation instead of the working directory's most recent one, which
// would be the wrong conversation whenever sessions share a cwd. The id is
// read from the agent CLI's own store rather than minted here, so it is
// quoted for the shell the way a fork's {id} already is.
func ReviveCommand(tool config.Tool, agentSessionID string) string {
	if agentSessionID != "" && tool.ResumeByIDCommand != "" {
		return strings.ReplaceAll(tool.ResumeByIDCommand, "{id}", tmux.ShellQuote(agentSessionID))
	}
	if tool.ResumePickerCommand != "" {
		return tool.ResumePickerCommand
	}
	if tool.ReviveCommand != "" {
		return tool.ReviveCommand
	}
	return tool.Command
}

// Variables is the profile with the tool's own variables over it.
func Variables(profile map[string]string, tool config.Tool) map[string]string {
	env := maps.Clone(profile)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, tool.Env)
	return env
}

// Environment resolves the shell command and environment a session
// launches with. Every session but a shell with no profile carries its id
// so the rename subcommand can find it, and the launch it belongs to, which
// is the agent_launched_at
// the caller stamps for it (zero for a row's first launch), so a
// conversation the agent reports lands on this launch only. The agent runs
// under the pid its line exports and records, so only it can report and the
// poller can read what its CLI keeps for that pid. cwd is where the agent
// starts. Tools backed by hooks additionally get the generated settings file
// and their status-file path, plus a clean slate from any earlier files under
// the same id. profile is the session's environment profile, under the
// manager's own variables so it cannot unhook the session. The warning is
// empty unless the tool's MCP registration timed out; the session then
// starts without the agent-manager tools.
func Environment(manager *hooks.Manager, toolName string, tool config.Tool, baseCommand, id, cwd string, launchedAt time.Time, profile map[string]string) (string, map[string]string, string, error) {
	var warning string
	if err := config.CheckSupported(toolName); err != nil {
		return "", nil, "", err
	}
	if err := config.CheckInstalled(baseCommand); err != nil {
		return "", nil, "", err
	}
	if err := config.CheckVersion(tool); err != nil {
		return "", nil, "", err
	}
	if err := manager.RemoveName(id); err != nil {
		return "", nil, "", err
	}
	if err := manager.SweepNameResults(time.Now()); err != nil {
		return "", nil, "", err
	}
	stamp := store.LaunchStamp(launchedAt)
	launch := strconv.FormatInt(stamp, 10)
	env := Variables(profile, tool)
	env[hooks.EnvSessionID], env[hooks.EnvLaunch] = id, launch
	if toolName == "grok" {
		// Grok's terminal theme leaves row backgrounds unpainted, and only its config file selects it.
		if err := ensureGrokTerminalTheme(); err != nil {
			return "", nil, "", err
		}
		// A shared leader runs every session's shell under the environment of the session that started it.
		baseCommand += " --no-leader"
	}
	if baseCommand == "" {
		// Exporting into a shell launch replaces tmux's login shell with a
		// non-login one, worth it only to carry a profile.
		if len(profile) == 0 {
			return "", nil, "", nil
		}
		return "", env, "", nil
	}
	if err := os.MkdirAll(manager.Dir(), 0o755); err != nil {
		return "", nil, "", err
	}
	command, err := mcpreg.Apply(mcpreg.Style(toolName, tool.MCP), Executable(), manager.Dir(), agentCommand(baseCommand), env)
	var timedOut *mcpreg.TimeoutError
	if errors.As(err, &timedOut) {
		// A CLI that stops answering must not keep the session from
		// starting. It starts without the agent-manager tools, and no marker
		// was written, so the next launch registers again.
		command, err = agentCommand(baseCommand), nil
		warning = timedOut.Error() + ": started without the agent-manager tools, will try again next time"
	}
	if err != nil {
		return "", nil, "", err
	}
	if tracksConversations {
		target := sessionreport.Target{Exe: Executable(), HooksDir: manager.Dir(), TelemetryFile: manager.TelemetryFile(id, stamp), Cwd: cwd}
		command, err = sessionreport.Apply(tool.SessionReport, target, command, env)
		if err != nil {
			return "", nil, "", err
		}
	}
	agentFile := manager.AgentFile(id)
	if tool.StatusSource != hooks.StatusSourceClaude {
		return asAgentProcess(agentFile, stamp, command), env, warning, nil
	}
	trackCommand := ""
	if tracksConversations && tool.SessionReport == sessionreport.StyleClaude {
		trackCommand = sessionreport.HookCommand(Executable(), sessionreport.StyleClaude, "session_id") + " --source source"
	}
	settingsPath, err := manager.WriteSettings(id, launch, trackCommand)
	if err != nil {
		return "", nil, "", err
	}
	if err := manager.Remove(id); err != nil {
		return "", nil, "", err
	}
	env[hooks.EnvStatusFile] = manager.StatusFile(id)
	return asAgentProcess(agentFile, stamp, command+" --settings "+tmux.ShellQuote(settingsPath)), env, warning, nil
}

// executablePath is settled as the process starts, while the binary it
// runs from is still where it was: a package upgrade later may remove it.
var executablePath = resolveExecutable()

// Executable names the binary generated MCP configs and hooks point at: the
// running manager, through the link it was started by when there is one.
// Linux resolves the link to its target, which for a Homebrew Cellar path
// is gone after the next upgrade while the link lives on.
func Executable() string {
	return executablePath
}

func resolveExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return "agent-manager"
	}
	return stableExecutable(exe, os.Args[0])
}

// stableExecutable prefers the path the shell found exe by, arg0, when it
// names exe.
func stableExecutable(exe, arg0 string) string {
	invoked, err := exec.LookPath(arg0)
	if err != nil {
		return exe
	}
	if invoked, err = filepath.Abs(invoked); err != nil {
		return exe
	}
	invokedInfo, err := os.Stat(invoked)
	if err != nil {
		return exe
	}
	exeInfo, err := os.Stat(exe)
	if err != nil || !os.SameFile(invokedInfo, exeInfo) {
		return exe
	}
	return invoked
}
