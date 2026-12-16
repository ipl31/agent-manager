package dialogs

import (
	"github.com/YoanWai/agent-manager/internal/ui/surface"
	tea "github.com/charmbracelet/bubbletea"
)

type QuitRoot interface {
	PaintQuit(hints [][2]string) string
	Quit(stopSessions bool) tea.Cmd
}

type QuitSurface struct {
	root QuitRoot
}

func NewQuitSurface(root QuitRoot) *QuitSurface { return &QuitSurface{root: root} }

func (s *QuitSurface) Key(h surface.Host, msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.String() {
	case "esc":
		h.Pop()
	case "k", "s":
		h.Pop()
		return true, s.root.Quit(msg.String() == "s")
	}
	return true, nil
}

func (s *QuitSurface) Click(surface.Host, int) tea.Cmd { return nil }

func (s *QuitSurface) Wheel(surface.Host, tea.KeyMsg) tea.Cmd { return nil }

func (s *QuitSurface) View(surface.Host, string) string { return s.root.PaintQuit(s.Footer()) }

func (s *QuitSurface) Footer() [][2]string {
	return [][2]string{{"k", "keep running"}, {"s", "stop all & quit"}, {"esc", "cancel"}}
}

func (s *QuitSurface) Owner() surface.Owner { return surface.Manager }

func (s *QuitSurface) Dismissible() bool { return true }

func (s *QuitSurface) Leave(surface.Host) {}
