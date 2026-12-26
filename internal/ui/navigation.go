package ui

import (
	"sort"
	"strings"
	"time"

	"bypass/internal/search"
	"bypass/internal/vault"
	"bypass/internal/workspace"
	tea "github.com/charmbracelet/bubbletea"
)

type entrySearchCache struct {
	db      *vault.Database
	key     string
	entries []vault.Entry
}

// navigationCache holds the derived sidebar tree, the per-view entry counts,
// and live entry pointers for one database state. Counts match filterEntries
// with an empty query.
type navigationCache struct {
	db     *vault.Database
	items  []navItem
	counts map[string]int
	byUUID map[string]*vault.Entry
}

// entryListCache holds the ordered entry list for the active view when no
// search query is applied, plus lazily built search documents for that list.
type entryListCache struct {
	db      *vault.Database
	key     string
	kind    string
	entries []vault.Entry
	docs    []search.Document
	byID    map[string]vault.Entry
}

type sidebarRow struct {
	index int // -1: a non-selectable section header or spacer
	label string
	count bool
}

// invalidateDataCaches drops derived views of the active database. Call it
// after in-place database mutations that keep the same Database pointer.
func (m *Model) invalidateDataCaches() {
	m.searchCache = nil
	m.navCache = nil
	m.listCache = nil
	m.detailCache = nil
}

func (m *Model) recordItemUse() {
	if e := m.selected(); e != nil {
		if s := m.ws.ActiveSession(); s != nil {
			m.ws.RecordAccess(s.ID, e.UUID, m.now())
			m.invalidateDataCaches()
		}
	}
}

func (m *Model) sidebarRows() []sidebarRow {
	items := m.navigation()
	var rows []sidebarRow
	sections := []string{"Views"}
	for _, item := range items {
		if item.kind == "tag" {
			sections = append(sections, "Tags")
			break
		}
	}
	sections = append(sections, "Groups")
	for _, section := range sections {
		if section != "Views" {
			rows = append(rows, sidebarRow{index: -1})
		}
		rows = append(rows, sidebarRow{index: -1, label: section})
		for i, item := range items {
			category := "Views"
			if item.kind == "tag" {
				category = "Tags"
			}
			if item.kind == "group" {
				category = "Groups"
			}
			if category == section {
				rows = append(rows, sidebarRow{index: i})
				if m.navRowHeight() == 2 {
					rows = append(rows, sidebarRow{index: i, count: true})
				}
			}
		}
	}
	return rows
}

func (m *Model) sidebarViewport(height int) ([]sidebarRow, int) {
	rows := m.sidebarRows()
	v := m.ws.ActiveView()
	if v == nil {
		return rows, 0
	}
	selected := 0
	for i, row := range rows {
		if row.index == v.NavIndex {
			selected = i
			break
		}
	}
	return rows, viewportOffset(selected, len(rows), max(1, height), v.NavOffset)
}

func baseNavigationItems() []navItem {
	return []navItem{{label: "All Entries", kind: "all", key: "all"}, {label: "Favorites", kind: "favorites", key: "favorites"}, {label: "Recent", kind: "recent", key: "recent"}, {label: "Bin", kind: "trash", key: "trash"}}
}

func (m *Model) buildNavigationCache(s *workspace.Session) *navigationCache {
	items := baseNavigationItems()
	db := s.Database()
	counts := map[string]int{}
	for _, kind := range []string{"all", "favorites", "recent", "trash", "tags", "accessed", "frequent"} {
		counts[kind] = 0
	}
	tags := map[string]bool{}
	byUUID := make(map[string]*vault.Entry, len(db.Entries))
	for i := range db.Entries {
		e := &db.Entries[i]
		if _, seen := byUUID[e.UUID]; !seen {
			byUUID[e.UUID] = e
		}
		if e.Recycled {
			counts["trash"]++
			continue
		}
		counts["all"]++
		counts["recent"]++
		if hasFavoriteTag(e.Tags) {
			counts["favorites"]++
		}
		counts["group:"+e.GroupUUID]++
		if len(e.Tags) > 0 {
			counts["tags"]++
		}
		if s.Usage[e.UUID].Count != 0 {
			counts["accessed"]++
			counts["frequent"]++
		}
		for j, raw := range e.Tags {
			tag := strings.TrimSpace(raw)
			if tag != raw || tag == "" || strings.EqualFold(tag, "Favorite") {
				continue
			}
			tags[tag] = true
			duplicate := false
			for k := 0; k < j; k++ {
				if e.Tags[k] == raw {
					duplicate = true
					break
				}
			}
			if !duplicate {
				counts["tag:"+tag]++
			}
		}
	}
	var tagNames []string
	for tag := range tags {
		tagNames = append(tagNames, tag)
	}
	sort.Strings(tagNames)
	for _, tag := range tagNames {
		items = append(items, navItem{label: tag, kind: "tag", value: tag, key: "tag:" + tag})
	}
	byID := make(map[string]vault.Group)
	children := make(map[string][]vault.Group)
	for _, g := range db.Groups {
		byID[g.UUID] = g
		children[g.ParentUUID] = append(children[g.ParentUUID], g)
		if g.Recycled && g.UUID != db.RecycleBinUUID && g.ParentUUID == db.RecycleBinUUID {
			counts["trash"]++
		}
	}
	visited := make(map[string]bool)
	var skipBranch func(vault.Group)
	skipBranch = func(g vault.Group) {
		if visited[g.UUID] {
			return
		}
		visited[g.UUID] = true
		for _, child := range children[g.UUID] {
			skipBranch(child)
		}
	}
	var visit func(vault.Group, int)
	visit = func(g vault.Group, depth int) {
		if visited[g.UUID] {
			return
		}
		if g.Recycled || g.UUID == db.RecycleBinUUID || db.RecycleBinEnabled && !db.RecycleBinVerified && strings.EqualFold(g.Name, "Recycle Bin") {
			skipBranch(g)
			return
		}
		visited[g.UUID] = true
		items = append(items, navItem{label: g.Name, kind: "group", group: g.UUID, key: "group:" + g.UUID, depth: depth})
		for _, child := range children[g.UUID] {
			visit(child, depth+1)
		}
	}
	for _, g := range db.Groups {
		if _, hasParent := byID[g.ParentUUID]; !hasParent {
			visit(g, 0)
		}
	}
	for _, g := range db.Groups {
		visit(g, 0)
	}
	return &navigationCache{db: db, items: items, counts: counts, byUUID: byUUID}
}

func (m *Model) buildNavigation() []navItem {
	s := m.ws.ActiveSession()
	if s == nil || s.Database() == nil {
		return baseNavigationItems()
	}
	if m.navCache != nil && m.navCache.db == s.Database() {
		return m.navCache.items
	}
	m.navCache = m.buildNavigationCache(s)
	return m.navCache.items
}

// navCounts returns cached per-view entry counts for the active database.
func (m *Model) navCounts() map[string]int {
	s := m.ws.ActiveSession()
	if s == nil || s.Database() == nil {
		return nil
	}
	if m.navCache == nil || m.navCache.db != s.Database() {
		m.navCache = m.buildNavigationCache(s)
	}
	return m.navCache.counts
}

func (m *Model) navByKey(key string) navItem {
	for _, item := range m.navigation() {
		if item.key == key {
			return item
		}
	}
	return navItem{label: "All Entries", kind: "all", key: "all"}
}
func (m *Model) currentNav() navItem {
	v := m.ws.ActiveView()
	if v == nil {
		return navItem{kind: "all", key: "all"}
	}
	items := m.navigation()
	if len(items) == 0 {
		return navItem{kind: "none", key: "none"}
	}
	return items[min(max(0, v.NavIndex), len(items)-1)]
}
func (m *Model) selectNav(index int) {
	v := m.ws.ActiveView()
	items := m.navigation()
	if v == nil || len(items) == 0 {
		return
	}
	v.NavIndex = min(max(0, index), len(items)-1)
	item := items[v.NavIndex]
	v.NavKey = item.key
	v.GroupUUID = item.group
	v.SelectedUUID = ""
	v.EntryOffset = 0
	v.DetailOffset = 0
	v.DetailManual = false
	m.normalize()
}
func (m *Model) remapNav() {
	v := m.ws.ActiveView()
	if v == nil {
		return
	}
	items := m.navigation()
	if len(items) == 0 {
		v.NavIndex = 0
		return
	}
	if v.NavKey != "" {
		for i, item := range items {
			if item.key == v.NavKey {
				v.NavIndex = i
				return
			}
		}
		v.NavIndex = 0
	}
	v.NavIndex = min(max(0, v.NavIndex), len(items)-1)
	v.NavKey = items[v.NavIndex].key
	v.GroupUUID = items[v.NavIndex].group
}
func navAllowsEntry(nav navItem, e *vault.Entry, s *workspace.Session) bool {
	if (nav.kind == "trash") != e.Recycled {
		return false
	}
	switch nav.kind {
	case "favorites":
		return hasFavoriteTag(e.Tags)
	case "group":
		return e.GroupUUID == nav.group
	case "tag":
		for _, tag := range e.Tags {
			if tag == nav.value {
				return true
			}
		}
		return false
	case "tags":
		return len(e.Tags) > 0
	case "accessed", "frequent":
		return s.Usage[e.UUID].Count != 0
	}
	return true
}

// navEntries returns the ordered entry list for nav without a search query.
func (m *Model) navEntries(s *workspace.Session, nav navItem) []vault.Entry {
	db := s.Database()
	if m.listCache != nil && m.listCache.db == db && m.listCache.key == nav.key {
		return m.listCache.entries
	}
	var entries []vault.Entry
	for _, e := range db.Entries {
		if !navAllowsEntry(nav, &e, s) {
			continue
		}
		entries = append(entries, e)
	}
	if nav.kind == "trash" {
		for _, group := range db.Groups {
			if group.Recycled && group.UUID != db.RecycleBinUUID && group.ParentUUID == db.RecycleBinUUID {
				entries = append(entries, vault.Entry{UUID: group.UUID, GroupUUID: group.ParentUUID, Recycled: true, OpaqueGroup: true, Fields: []vault.Field{{Name: "Title", Value: group.Name + "/"}}})
			}
		}
	}
	switch nav.kind {
	case "recent":
		last := func(e vault.Entry) time.Time {
			if used := s.Usage[e.UUID].Last; used.After(e.Modified) {
				return used
			}
			return e.Modified
		}
		sort.SliceStable(entries, func(i, j int) bool { return last(entries[i]).After(last(entries[j])) })
	case "accessed":
		sort.SliceStable(entries, func(i, j int) bool { return s.Usage[entries[i].UUID].Last.After(s.Usage[entries[j].UUID].Last) })
	case "frequent":
		sort.SliceStable(entries, func(i, j int) bool {
			a, b := s.Usage[entries[i].UUID], s.Usage[entries[j].UUID]
			if a.Count != b.Count {
				return a.Count > b.Count
			}
			return a.Last.After(b.Last)
		})
	}
	if entries == nil {
		entries = []vault.Entry{}
	}
	m.listCache = &entryListCache{db: db, key: nav.key, kind: nav.kind, entries: entries}
	return entries
}

// searchDocuments returns the cached search documents and entry index for a
// cached nav entry list. Bin keeps entries from search-disabled groups.
func (m *Model) searchDocuments(s *workspace.Session, c *entryListCache) ([]search.Document, map[string]vault.Entry) {
	if c.docs != nil {
		return c.docs, c.byID
	}
	entries := c.entries
	if c.kind != "trash" {
		searchable := make(map[string]bool, len(s.Database().Groups))
		for _, g := range s.Database().Groups {
			searchable[g.UUID] = g.SearchEnabled
		}
		filtered := make([]vault.Entry, 0, len(entries))
		for _, e := range entries {
			if searchable[e.GroupUUID] {
				filtered = append(filtered, e)
			}
		}
		entries = filtered
	}
	c.docs = s.Core.SearchDocuments(entries)
	c.byID = make(map[string]vault.Entry, len(entries))
	for _, e := range entries {
		c.byID[e.UUID] = e
	}
	return c.docs, c.byID
}

func (m *Model) filterEntries(nav navItem, query string) []vault.Entry {
	s := m.ws.ActiveSession()
	if s == nil || s.Database() == nil {
		return nil
	}
	if nav.kind == "none" {
		return nil
	}
	if query == "" {
		return m.navEntries(s, nav)
	}
	cacheKey := nav.key + "\x00" + query
	if m.searchCache != nil && m.searchCache.db == s.Database() && m.searchCache.key == cacheKey {
		return m.searchCache.entries
	}
	m.navEntries(s, nav)
	docs, byID := m.searchDocuments(s, m.listCache)
	matches, err := search.Find(query, docs)
	if err != nil || len(matches) == 0 {
		return []vault.Entry{}
	}
	result := make([]vault.Entry, 0, len(matches))
	for _, match := range matches {
		result = append(result, byID[match.ID])
	}
	return result
}
func (m *Model) refreshSearchCache() {
	s, v := m.ws.ActiveSession(), m.ws.ActiveView()
	if s == nil || s.Database() == nil || v == nil || v.Query == "" || m.gate.Protected() {
		return
	}
	nav := m.currentNav()
	key := nav.key + "\x00" + v.Query
	if m.searchCache == nil || m.searchCache.db != s.Database() || m.searchCache.key != key {
		m.searchCache = &entrySearchCache{db: s.Database(), key: key, entries: m.filterEntries(nav, v.Query)}
	}
}

func (m *Model) beginSearch(global bool) tea.Cmd {
	v := m.ws.ActiveView()
	if v == nil {
		return nil
	}
	origin := *v
	m.searchOrigin = &origin
	m.searchError = ""
	m.hideReveal()
	if global {
		v.NavKey = "all"
		v.GroupUUID = ""
		m.remapNav()
	}
	// Slash always searches the central entry list. In narrow mode, changing
	// Focus also navigates the single visible pane to the entry list.
	v.Focus = 1
	m.searching = true
	m.previousQuery = v.Query
	m.query.set(m.previousQuery)
	return nil
}
func (m *Model) searchKey(k tea.KeyMsg) tea.Cmd {
	v := m.ws.ActiveView()
	if v == nil {
		return nil
	}
	switch k.String() {
	case "esc":
		if m.searchOrigin != nil {
			*v = *m.searchOrigin
		}
		m.endSearch()
		m.normalize()
	case "enter":
		if _, err := search.Find(m.query.value(), nil); err != nil {
			m.searchError = "Invalid search. Check fields and quotes."
			return nil
		}
		m.endSearch()
		m.remapNav()
		m.normalize()
	default:
		m.query.update(k)
		v.Query = m.query.value()
		m.searchError = ""
		m.remapNav()
		m.normalize()
	}
	return nil
}
func (m *Model) endSearch() {
	m.searching = false
	m.searchOrigin = nil
	m.query.clear()
	m.previousQuery = ""
	m.searchError = ""
}
func (m *Model) clearFilter() bool {
	v := m.ws.ActiveView()
	if v == nil {
		return false
	}
	if v.Query != "" {
		v.Query = ""
		m.searchCache = nil
		m.normalize()
		return true
	}
	return false
}

func (m *Model) highlightText(text, query, field string) string {
	text = safe(text)
	positions := search.Positions(query, field, text)
	if len(positions) == 0 {
		return text
	}
	marked := map[int]bool{}
	for _, pos := range positions {
		marked[pos] = true
	}
	var b strings.Builder
	for i, r := range []rune(text) {
		if marked[i] {
			b.WriteString(m.colors().inactive.Render(string(r)))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
