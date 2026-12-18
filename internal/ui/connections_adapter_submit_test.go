package ui

import (
	"slices"
	"testing"

	uilink "github.com/YoanWai/agent-manager/internal/ui/connections/link"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	tea "github.com/charmbracelet/bubbletea"
)

func TestRemoteQuickBurstKeepsEachPromptAndTarget(t *testing.T) {
	for _, firstSpawn := range []bool{false, true} {
		name := "send then send"
		if firstSpawn {
			name = "spawn then send"
		}
		t.Run(name, func(t *testing.T) {
			fake := &fakeSSH{}
			m := connectedModel(t, fake)
			m.rail.Focus(boxSession("s1"))
			if firstSpawn {
				m.rail.Focus(boxGroup)
			}
			m.openQuickMode()
			m.quick().Input.SetValue("first")
			_, first := m.handleQuickKey(tea.KeyMsg{Type: tea.KeyEnter})
			if first == nil {
				t.Fatal("first Enter did not accept a request")
			}
			lane := m.effects.Pane(uieffects.PaneKey{Host: "box", ID: "s1"})
			firstJob := lane.Active
			if firstSpawn {
				firstJob = m.effects.Remote.Active
			}
			firstRequest := firstJob.Request.(uilink.Call)
			m.rail.Focus(boxSession("s1"))
			m.applyRailDecision(uirail.Decision{SelectionEffect: uirail.SelectionEffectPreview})
			m.handleQuickKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("second")})
			if got := m.quick().Input.Value(); got != "second" {
				t.Fatalf("next prompt = %q", got)
			}
			_, second := m.handleQuickKey(tea.KeyMsg{Type: tea.KeyEnter})
			var secondJob *uieffects.Job
			if firstSpawn {
				if second == nil || lane.Active == nil {
					t.Fatal("send waited for the unrelated spawn")
				}
				secondJob = lane.Active
			} else {
				if second != nil || len(lane.Pending) != 1 {
					t.Fatalf("second send did not wait in its pane lane, status=%q", m.errBar.text)
				}
				secondJob = lane.Pending[0]
			}
			secondRequest := secondJob.Request.(uilink.Call)
			if secondRequest.Submission.ID == firstRequest.Submission.ID {
				t.Fatal("submissions share an identity")
			}
			m.runRemoteCmd(t, first)
			calls := fake.taken()
			if len(calls) != 2 || !slices.Equal(calls[1], []string{"type", "--json", "--", "s1", "second"}) {
				t.Fatalf("remote calls = %q", calls)
			}
		})
	}
}
