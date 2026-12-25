package vault

// GroupReferenceComponents returns group names relative to a top-level root.
// It follows UUIDs rather than display paths, which can contain slashes in names.
func GroupReferenceComponents(db *Database, groupID string) ([]string, bool) {
	if db == nil || groupID == "" {
		return nil, false
	}
	groups := make(map[string]Group, len(db.Groups))
	for _, group := range db.Groups {
		if _, exists := groups[group.UUID]; exists || group.UUID == "" {
			return nil, false
		}
		groups[group.UUID] = group
	}
	var reversed []string
	seen := make(map[string]bool)
	for groupID != "" {
		if seen[groupID] {
			return nil, false
		}
		seen[groupID] = true
		group, ok := groups[groupID]
		if !ok {
			return nil, false
		}
		if group.ParentUUID == "" {
			break
		}
		reversed = append(reversed, group.Name)
		groupID = group.ParentUUID
	}
	names := make([]string, len(reversed))
	for i := range reversed {
		names[len(reversed)-1-i] = reversed[i]
	}
	return names, true
}
