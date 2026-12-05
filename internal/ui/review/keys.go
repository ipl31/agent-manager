package review

import (
	"path/filepath"

	"github.com/YoanWai/agent-manager/internal/keybind"
	tea "github.com/charmbracelet/bubbletea"
)

// EffectiveHelpBinding is the configured help key less any key the keymap
// already gives another action.
func EffectiveHelpBinding(configured keybind.Binding) keybind.Binding {
	var keys []keybind.Key
	for _, key := range configured.Keys() {
		if b, ok := bindingFor(keybind.Normalize(key.Tea())); !ok || b.Action == keybind.Help {
			keys = append(keys, key)
		}
	}
	return keybind.Keys(keys...)
}

// Key owns Review's complete key priority. Root interprets navigation and runs
// the concrete I/O requests, but cannot bypass draft or confirmation modes.
func (m *Model) Key(msg tea.KeyMsg, ctx KeyContext) KeyResult {
	m.notice = ""
	if m.annotationOpen {
		return m.AnnotationKey(msg)
	}
	if m.sendConfirm {
		switch msg.String() {
		case "enter", "y":
			m.sendConfirm = false
			if ctx.SendError != "" {
				return KeyResult{Error: ctx.SendError, Consumed: true}
			}
			if !ctx.PersistenceAvailable {
				return KeyResult{Error: "review state is unavailable", Consumed: true}
			}
			result := m.BeginSend()
			return KeyResult{Requests: result.Requests, Error: result.Error, Consumed: true}
		case "esc", "q":
			m.sendConfirm = false
		}
		return KeyResult{Consumed: true}
	}
	key := keybind.Normalize(msg.String())
	b, ok := bindingFor(msg.String())
	if !ok || b.Action == keybind.Help {
		if ctx.HelpKey.Has(key) {
			return KeyResult{Consumed: true, Navigation: NavigationHelp}
		}
		return KeyResult{}
	}
	return m.run(b.Action, ctx)
}

// RunAction runs one of Review's actions by name, as a click on a control
// that names it does. A draft or a send prompt keeps the input, as it keeps
// the keys.
func (m *Model) RunAction(name string, ctx KeyContext) KeyResult {
	if m.paused() {
		return KeyResult{Consumed: true}
	}
	m.notice = ""
	return m.run(name, ctx)
}

func (m *Model) run(name string, ctx KeyContext) KeyResult {
	height := max(ctx.CodeHeight, 1)
	result := KeyResult{Consumed: true}
	switch name {
	case keybind.ReviewClose:
		result.Navigation = NavigationExit
	case keybind.Help:
		result.Navigation = NavigationHelp
	case keybind.ReviewLineUp:
		m.MoveCursor(-1, height)
	case keybind.ReviewLineDown:
		m.MoveCursor(1, height)
	case keybind.ReviewHalfDown:
		m.MoveCursor(height/2, height)
	case keybind.ReviewHalfUp:
		m.MoveCursor(-height/2, height)
	case keybind.ReviewPageUp:
		m.MoveCursor(-height, height)
	case keybind.ReviewPageDown:
		m.MoveCursor(height, height)
	case keybind.ReviewTop:
		m.First()
	case keybind.ReviewBottom:
		m.Last(height)
	case keybind.ReviewNextFile:
		result.Requests = m.SwitchFile(1)
	case keybind.ReviewPrevFile:
		result.Requests = m.SwitchFile(-1)
	case keybind.ReviewNextChange:
		m.JumpChange(1, height)
	case keybind.ReviewPrevChange:
		m.JumpChange(-1, height)
	case keybind.ReviewScope:
		if request, ok := m.CycleScope(); ok {
			result.Requests.Load = &request
			result.Requests.StartupTick = true
		}
	case keybind.ReviewRepo:
		result.Navigation = NavigationRepoPicker
	case keybind.ReviewBranch:
		result.Navigation = NavigationBranchPicker
	case keybind.ReviewTarget:
		result.Navigation = NavigationBasePicker
	case keybind.ReviewCommitPicker:
		result.Navigation = NavigationCommitPicker
	case keybind.ReviewOlderCommit:
		result.Requests = m.stepCommit(1)
	case keybind.ReviewNewerCommit:
		result.Requests = m.stepCommit(-1)
	case keybind.ReviewOldestCommit:
		result.Requests = m.stepCommit(len(m.commits))
	case keybind.ReviewNewestCommit:
		result.Requests = m.stepCommit(-len(m.commits))
	case keybind.ReviewLayout:
		m.ToggleSideBySide(height)
	case keybind.ReviewCodeOnly:
		result.Requests = m.ToggleCodeOnly()
	case keybind.ReviewReviewed:
		if !ctx.PersistenceAvailable {
			result.Error = "review state is unavailable"
		} else {
			result.Requests = m.ToggleReviewed()
		}
	case keybind.ReviewMarkAll:
		if !ctx.PersistenceAvailable {
			result.Error = "review state is unavailable"
		} else {
			result.Requests = m.MarkAll()
		}
	case keybind.ReviewComment:
		m.OpenAnnotation()
	case keybind.ReviewDiscard:
		result.Requests, result.Error = m.DiscardOrToggle(ctx.PersistenceAvailable)
	case keybind.ReviewSend:
		if m.DraftCount() == 0 {
			result.Error = "no comments to send - press c on a line first"
		} else {
			m.sendConfirm = true
		}
	case keybind.ReviewOpenFile:
		result.Requests.FileCheck = m.OpenFileRequest()
	default:
		result.Consumed = false
	}
	return result
}

func (m Model) OpenFileRequest() *FileCheckRequest {
	fd := m.currentFile()
	if fd == nil || m.fileHidden(fd) || m.set.Repo.Root == "" {
		return nil
	}
	return &FileCheckRequest{TargetID: m.target.ID, RepoRoot: m.repoSel, Generation: m.gen, Path: filepath.Join(m.set.Repo.Root, fd.File.Path)}
}

func (m *Model) ApplyFileCheck(result FileCheckResult) (string, bool) {
	req := result.Request
	if !m.active || req.TargetID != m.target.ID || req.RepoRoot != m.repoSel || req.Generation != m.gen {
		return "", false
	}
	fd := m.currentFile()
	if fd == nil || filepath.Join(m.set.Repo.Root, fd.File.Path) != req.Path {
		return "", false
	}
	return req.Path, true
}

func (m *Model) stepCommit(delta int) Requests {
	request, ok := m.StepCommit(delta)
	if !ok {
		return Requests{}
	}
	return Requests{Load: &request, StartupTick: true}
}
