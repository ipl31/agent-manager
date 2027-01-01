package spawn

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
}
