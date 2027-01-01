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
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/ui/composer"
	uilink "github.com/YoanWai/agent-manager/internal/ui/connections/link"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	"github.com/YoanWai/agent-manager/internal/ui/spawn"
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
		for _, outcome := range []string{"success", "upload failed", "acknowledgement lost", "connection refused", "banner timeout", "destination changed", "form edited", "form edited and acknowledgement lost", "instructions changed", "instructions changed and acknowledgement lost"} {
			if (strings.HasPrefix(outcome, "form edited") || strings.HasPrefix(outcome, "instructions changed")) && mode != "New Session" {
				continue
			}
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
						if outcome == "banner timeout" {
							return nil, []byte("Connection timed out during banner exchange\r\nConnection to 192.0.2.10 port 22 timed out\r\n"), fakeExit(255)
						}
						if outcome == "connection refused" {
							return nil, []byte("ssh: connect to host box port 22: Connection refused"), fakeExit(255)
						}
						for _, word := range words {
							if strings.Contains(word, "between") {
								prompts = append(prompts, strings.TrimPrefix(word, "--prompt="))
							}
						}
						if strings.HasSuffix(outcome, "acknowledgement lost") {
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
				if outcome == "destination changed" {
					m.ssh.AdoptOrder([]store.Connection{{Name: "box", Destination: "me@replacement"}})
				}
				if strings.HasPrefix(outcome, "instructions changed") {
					m.form().SetSaved([]spawn.Saved{{Name: "Review", Text: "review these changes"}}, nil)
					focusSavedRow(t, m)
					m.handleFormKey(tea.KeyMsg{Type: tea.KeyRight})
					if m.form().SavedText() != "review these changes" {
						t.Fatal("saved instructions never changed")
					}
				}
				edited := strings.HasPrefix(outcome, "form edited")
				var newImage string
				if edited {
					prompt.Input.SetCursor(0)
					prompt.ChipKey(pasteRoot{m}, composer.Form, tea.KeyMsg{Type: tea.KeyDelete})
					newImage = filepath.Join(t.TempDir(), "new.png")
					testenv.Must(t, os.WriteFile(newImage, []byte("third"), 0o600))
					prompt.Attachments = append(prompt.Attachments, composer.Attachment{ID: 3, Path: newImage})
					prompt.Input.SetValue("between [Image #1] [Image #3]")
					m.form().SetName("renamed")
				}
				m.runRemoteCmd(t, cmd)
				if outcome == "destination changed" {
					if len(uploads) != 0 || len(prompts) != 0 || prompt.Input.Value() != draft || len(prompt.Attachments) != 2 {
						t.Fatalf("changed destination got uploads %q or prompts %q, draft %q", uploads, prompts, prompt.Input.Value())
					}
					return
				}
				if !slices.Equal(uploads, []string{"first", "second"}) {
					t.Fatalf("uploads = %q", uploads)
				}
				if outcome == "upload failed" || outcome == "connection refused" || outcome == "banner timeout" {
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
				if strings.HasPrefix(outcome, "instructions changed") {
					if _, open := m.formFor(prompt.Gen); !open || m.form().SavedText() != "review these changes" || prompt.Input.Value() != draft || len(prompt.Attachments) != 2 {
						t.Fatal("completion discarded the edited instructions or their draft")
					}
					return
				}
				if edited {
					if _, open := m.formFor(prompt.Gen); !open || prompt.Input.Value() != "between [Image #1] [Image #3]" {
						t.Fatal("completion discarded a newer draft")
					}
					if _, err := os.Stat(newImage); err != nil {
						t.Fatal(err)
					}
					return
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

func TestRemoteQuickAltEnterSharesPasteUntilBothOwnersReleaseIt(t *testing.T) {
	for _, draftFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("draft-first=%t", draftFirst), func(t *testing.T) {
			m := connectedModel(t, &fakeSSH{})
			m.rail.Focus(boxSession("s1"))
			m.openQuickMode()
			q := m.quick()
			dir := t.TempDir()
			path := filepath.Join(dir, "paste.png")
			testenv.Must(t, os.WriteFile(path, []byte("png"), 0o600))
			testenv.Must(t, os.Chmod(dir, 0o500))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			q.Input.SetValue("look " + composer.Token(1))
			q.Attachments = []composer.Attachment{{ID: 1, Path: path}}
			_, cmd := m.handleQuickKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
			if cmd == nil || len(q.Attachments) != 1 || q.Attachments[0].Path != path || q.Message() != "look "+path {
				t.Fatalf("kept draft = %q, chips = %v", q.Input.Value(), q.Attachments)
			}
			call := m.effects.Remote.Active.Request.(uilink.Call)
			releaseDelivery := func() { linkRoot{m}.DropCallImages(call)() }
			testenv.Must(t, os.Chmod(dir, 0o700))
			first, second := releaseDelivery, q.Release
			if draftFirst {
				first, second = second, first
			}
			first()
			if data, err := os.ReadFile(path); err != nil || string(data) != "png" {
				t.Fatalf("the remaining owner lost the paste: %q, %v", data, err)
			}
			second()
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("both owners released the paste, stat err = %v", err)
			}
		})
	}
}
