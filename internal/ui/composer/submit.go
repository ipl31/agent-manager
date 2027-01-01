package composer

import (
	"slices"

	"github.com/YoanWai/agent-manager/internal/clipboard"
	"github.com/YoanWai/agent-manager/internal/ui/spawn"
	tea "github.com/charmbracelet/bubbletea"
)

// HoldImages keeps the submitted files available while the form can still
// edit or discard its draft. Its release returns just the detached files.
func (c *Composer) HoldImages() func() []Attachment {
	c.heldImages = slices.Clone(c.Attachments)
	return func() []Attachment {
		held := c.heldImages
		c.heldImages = nil
		return slices.DeleteFunc(held, func(image Attachment) bool {
			return slices.Contains(c.Attachments, image)
		})
	}
}

func (c *Composer) Submission() spawn.Submission {
	return spawn.Submission{ID: c.submitted + 1, Draft: c.Input.Value(), Saved: slices.Clone(c.Saved)}
}

// Reset clears the draft after it is accepted or dropped and forgets any
// clipboard probe still in flight. It reports whether a probe was pending
// so the root can advance Gen and fence its late reply.
func (c *Composer) Reset() bool {
	pending := c.pendingProbes > 0
	c.pendingProbes = 0
	c.Input.SetValue("")
	c.Saved = nil
	c.Attachments = nil
	return pending
}

// Accepted images belong to the delivery request.
func (c *Composer) Accept(submission spawn.Submission) bool {
	c.submitted = submission.ID
	return c.Reset()
}

func (c *Composer) Untouched(id uint64) bool {
	return c.submitted == id && c.Input.Value() == "" && len(c.Saved) == 0 && len(c.Attachments) == 0
}

func (c *Composer) Restore(submission spawn.Submission) bool {
	if !c.Untouched(submission.ID) {
		return false
	}
	c.Input.SetValue(submission.Draft)
	c.Saved = submission.Saved
	return true
}

// KeepImages puts a sent prompt's images back on its chips under names of
// their own, since the delivery deletes the names it took if it is refused.
func (c *Composer) KeepImages(h Host, images []Attachment) tea.Cmd {
	var cmds []tea.Cmd
	for _, image := range images {
		path, err := clipboard.LinkPaste(image.Path)
		c.Attachments = append(c.Attachments, Attachment{
			ID: image.ID, Path: path, LeadPad: image.LeadPad, TrailPad: image.TrailPad,
		})
		if err != nil {
			h.ReportErr("could not keep the pasted image: " + err.Error())
			cmds = append(cmds, c.removeImage(image.ID))
		}
	}
	return tea.Batch(cmds...)
}
