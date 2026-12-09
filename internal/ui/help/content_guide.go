package help

import (
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	"github.com/charmbracelet/x/ansi"
)

func guideLines(ctx Context) []string {
	mode := ctx.Glyphs.Mode
	list := func(label, action string) string {
		return titledWith(label, ctx.ListKeys, mode, action)
	}
	session := func(label, action string) string {
		return titledWith(label, ctx.SessionKeys, mode, action)
	}
	sections := []struct {
		title, body string
	}{
		{"Spawn an agent on a task",
			"Open " + list("New session", keybind.NewSession) + " to choose the CLI, directory and starting prompt. " +
				"For a group's default directory, select the group, open " + list("Quick prompt", keybind.Prompt) + " and send the task."},
		{"Answer without attaching",
			"Use " + list("the attention filter", keybind.Filter) + " to find waiting, finished and errored sessions. " +
				"Select an agent, open " + list("Quick prompt", keybind.Prompt) + " and press enter to send. " +
				"Paste a screenshot with ctrl+v. To take the latest reply with you, open " + list("Copy", keybind.CopyReply) + " and choose reply (y)."},
		{"Review a diff and send comments",
			"Select a session and open " + list("Review", keybind.Review) + ", or reach it " + session("from inside the session", keybind.Review) + ". " +
				"Select a changed file and a line. Use c to draft a comment and C to send your drafts back as one review round."},
		{"Free RAM and resume the conversation",
			"Select a session and choose " + list("Kill", keybind.Kill) + ". Its row stays in the list. Use " + list("Revive", keybind.Revive) +
				" to resume the saved conversation. To continue in a second session, use " + list("Fork", keybind.Fork) + " when the CLI supports it."},
		{"Give an agent its own worktree",
			"In " + list("New session", keybind.NewSession) + ", choose a Git repository and turn on worktree. " +
				"When spawning from " + list("Quick prompt", keybind.Prompt) + ", toggle worktree with ctrl+t."},
		{"Open a shell under an agent",
			"Select the session and choose " + list("New terminal tab", keybind.Terminal) + ". The shell opens in the agent's directory and appears under its row. " +
				"From inside a session, " + session("return to the list", keybind.Detach) + "."},
		{"Have one agent start another",
			"Ask the agent to start another Agent Manager session for a named task. It can use the create_session MCP tool when available, or agent-manager spawn from a shell."},
		{"Set up your workspace",
			"In " + list("Settings", keybind.Settings) + ", use sessions layout to give the list the whole screen, or keybindings to remap the list and session controls."},
	}

	chrome := presentation.ChromeFor(mode)
	var lines []string
	for _, section := range sections {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		title := presentation.KeyLabel(mode, section.title)
		for _, line := range strings.Split(ansi.Wrap(title, max(ctx.Width-2, 1), ""), "\n") {
			lines = append(lines, presentation.Divider(line, ctx.Width, ctx.Styles.Section, ctx.Styles.Rule, chrome.SectionGlyph))
		}
		body := presentation.KeyLabel(mode, section.body)
		for _, line := range strings.Split(ansi.Wrap(body, max(ctx.Width, 1), ""), "\n") {
			lines = append(lines, ctx.Styles.Muted.Render(line))
		}
	}
	return lines
}
