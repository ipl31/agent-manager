package rail

func (m *Model) toggleMark(row Selection) {
	key := row.key()
	if m.marks[key] {
		delete(m.marks, key)
		return
	}
	if m.marks == nil {
		m.marks = make(map[string]bool)
	}
	m.marks[key] = true
}

// Marked resolves identities against the inventory, including rows hidden by
// folds and filters. Rows that leave the active or archived list lose marks.
func (m Model) Marked() []Selection {
	if len(m.marks) == 0 {
		return nil
	}
	var marked []Selection
	add := func(host string, sessions []Session, groups map[string]bool) {
		for _, sess := range sessions {
			if sess.Archived != m.showArchived || !m.showArchived && effectivelyArchived(groups, sess.Group) {
				continue
			}
			row := Selection{Kind: SessionRow, SessionID: sess.ID, Host: host, Group: sess.Group}
			if m.marks[row.key()] {
				marked = append(marked, row)
			}
		}
	}
	add("", m.snapshot.Sessions, m.snapshot.ArchivedGroups)
	for _, host := range m.snapshot.Hosts {
		add(host.Name, host.Sessions, host.ArchivedGroups)
	}
	return marked
}

func (m Model) rowIntent(kind ActionKind, target Selection) Intent {
	intent := Intent{Kind: kind, Target: target}
	switch kind {
	case Archive, Restore, Kill, Revive, Delete, MoveToGroup, MarkIdle:
		intent.Marked = m.Marked()
	}
	return intent
}
