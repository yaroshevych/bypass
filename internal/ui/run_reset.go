package ui

func (m *Model) clearRunReplies() {
	if m.runs == nil {
		return
	}
	for secrets := range m.runs.replies {
		secrets.Clear()
		delete(m.runs.replies, secrets)
	}
}

func (m *Model) beginRunPermissionReset() {
	if m.runs == nil {
		return
	}
	clear(m.runs.grants)
	m.clearRunReplies()
	m.runs.permissionEpoch++
	m.setNotice("session permissions reset", false)
}
