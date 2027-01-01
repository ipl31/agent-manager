package spawn

import (
	"os"
	"sync"
	"sync/atomic"
)

// Submission identifies one accepted prompt within a composer.
type Submission struct {
	ID    uint64
	Draft string
	Saved []Saved
}

// Attachment is one pasted image: the id its token carries, and the temp
// file the clipboard read wrote (empty while that read is in flight).
type Attachment struct {
	ID   int
	Path string
	// Spacing the paste added around the token, given back when the chip
	// goes away so the sentence reads as it did before.
	LeadPad  bool
	TrailPad bool
	owner    *pasteOwner
}

type pasteOwner struct {
	refs     *atomic.Int64
	released sync.Once
}

// Share gives the retained draft and delivery separate ownership of one file.
func (a *Attachment) Share() Attachment {
	if a.owner == nil {
		refs := new(atomic.Int64)
		refs.Store(1)
		a.owner = &pasteOwner{refs: refs}
	}
	a.owner.refs.Add(1)
	peer := *a
	peer.owner = &pasteOwner{refs: a.owner.refs}
	return peer
}

// Release deletes a paste when its final owner lets it go.
func (a Attachment) Release() {
	if a.owner == nil {
		if a.Path != "" {
			_ = os.Remove(a.Path)
		}
		return
	}
	a.owner.released.Do(func() {
		if a.owner.refs.Add(-1) == 0 && a.Path != "" {
			_ = os.Remove(a.Path)
		}
	})
}
