package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/clipboard"
	"github.com/YoanWai/agent-manager/internal/remote"
	"github.com/YoanWai/agent-manager/internal/remote/remotetest"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/ui/composer"
	uilink "github.com/YoanWai/agent-manager/internal/ui/connections/link"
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
			firstRequest := m.effects.Remote.Active.Request.(uilink.Call)
			m.rail.Focus(boxSession("s1"))
			m.applyRailDecision(uirail.Decision{SelectionEffect: uirail.SelectionEffectPreview})
			m.handleQuickKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("second")})
			if got := m.quick().Input.Value(); got != "second" {
				t.Fatalf("next prompt = %q", got)
			}
			m.handleQuickKey(tea.KeyMsg{Type: tea.KeyEnter})
			if len(m.effects.Remote.Pending) != 1 {
				t.Fatalf("later Enter refused, status=%q", m.errBar.text)
			}
			secondRequest := m.effects.Remote.Pending[0].Request.(uilink.Call)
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

func TestRemoteImagePromptSubmission(t *testing.T) {
	for _, mode := range []string{"quick send", "quick spawn", "New Session"} {
		for _, outcome := range []string{"success", "upload failed", "acknowledgement lost"} {
			t.Run(mode+"/"+outcome, func(t *testing.T) {
				fake := &fakeSSH{}
				m := connectedModel(t, fake)
				var uploads, prompts []string
				m.ssh.Client = testRemoteClient(t, remote.WithInputRunner(func(ctx context.Context, argv []string, input io.Reader) ([]byte, []byte, error) {
					words, err := remotetest.Words(argv)
					if err != nil {
						return nil, nil, err
					}
					switch words[1] {
					case clipboard.ReceivePasteCommand:
						data, err := io.ReadAll(input)
						if err != nil {
							return nil, nil, err
						}
						uploads = append(uploads, string(data))
						if len(uploads) == 2 && outcome == "upload failed" {
							return remotetest.Answer(nil), []byte("disk full"), fakeExit(1)
						}
						return remotetest.Answer(fmt.Appendf(nil, "%q", "/host/"+string(data)+".png")), nil, nil
					case "type", "spawn":
						for _, word := range words {
							if strings.Contains(word, "between") {
								prompts = append(prompts, strings.TrimPrefix(word, "--prompt="))
							}
						}
						if outcome == "acknowledgement lost" {
							return nil, []byte("connection lost"), fakeExit(255)
						}
					}
					return fake.run(ctx, argv)
				}))

				m.ssh.Client.SetConnections([]remote.Connection{{Name: "box", Destination: "me@box"}})
				target := boxGroup
				if mode == "quick send" {
					target = boxSession("s1")
				}
				m.rail.Focus(target)
				var prompt *composer.Composer
				if mode == "New Session" {
					m.openForm()
					m.form().SetName("job")
					prompt = m.formPromptFor()
				} else {
					m.openQuickMode()
					prompt = &m.quick().Composer
				}
				draft := "[Image #2] between [Image #1]"
				prompt.Input.SetValue(draft)
				for i, data := range []string{"first", "second"} {
					path := filepath.Join(t.TempDir(), "paste.png")
					testenv.Must(t, os.WriteFile(path, []byte(data), 0o600))
					prompt.Attachments = append(prompt.Attachments, composer.Attachment{ID: i + 1, Path: path})
				}
				submit := func() tea.Cmd {
					if mode == "New Session" {
						_, cmd := m.submitForm()
						return cmd
					}
					_, cmd := m.handleQuickKey(tea.KeyMsg{Type: tea.KeyEnter})
					return cmd
				}
				cmd := submit()
				if cmd == nil {
					t.Fatalf("submission refused: %q", m.errBar.text)
				}
				m.runRemoteCmd(t, cmd)
				if !slices.Equal(uploads, []string{"first", "second"}) {
					t.Fatalf("uploads = %q", uploads)
				}
				if outcome == "upload failed" {
					if len(prompts) != 0 || prompt.Input.Value() != draft || len(prompt.Attachments) != 2 {
						t.Fatalf("prompts = %q, draft = %q, chips = %v", prompts, prompt.Input.Value(), prompt.Attachments)
					}
					for _, image := range prompt.Attachments {
						if _, err := os.Stat(image.Path); err != nil {
							t.Fatal(err)
						}
					}
					return
				}
				if !slices.Equal(prompts, []string{"/host/second.png between /host/first.png"}) {
					t.Fatalf("prompts = %q", prompts)
				}
				if mode == "New Session" {
					if _, open := m.formFor(prompt.Gen); open {
						t.Fatal("submitted form is still open")
					}
				} else if next := submit(); next != nil || prompt.Input.Value() != "" || len(prompt.Attachments) != 0 {
					t.Fatalf("prompt offered again: %q, %v", prompt.Input.Value(), prompt.Attachments)
				}
			})
		}
	}
}
