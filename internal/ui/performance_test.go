package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"bypass/internal/platform"
	"bypass/internal/vault"
)

func largeModel(n int) *Model {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	db := &vault.Database{Path: "/tmp/large.kdbx", RootUUID: "root", Name: "large"}
	db.Groups = []vault.Group{{UUID: "root", Name: "Root", SearchEnabled: true}}
	for i := 0; i < 20; i++ {
		db.Groups = append(db.Groups, vault.Group{UUID: fmt.Sprintf("g%d", i), ParentUUID: "root", Name: fmt.Sprintf("Group %d", i), SearchEnabled: true})
	}
	for i := 0; i < n; i++ {
		db.Entries = append(db.Entries, vault.Entry{
			UUID:      fmt.Sprintf("e%d", i),
			GroupUUID: fmt.Sprintf("g%d", i%20),
			GroupPath: "/Root/Group/",
			Modified:  now,
			Tags:      []string{"work", "personal"},
			Fields: []vault.Field{
				{Name: "Title", Value: fmt.Sprintf("Entry Title %d with some longer text", i)},
				{Name: "UserName", Value: fmt.Sprintf("user%d@example.test", i)},
				{Name: "Password", Value: "secret", Protected: true},
				{Name: "URL", Value: fmt.Sprintf("https://site%d.example.test/login", i)},
				{Name: "Notes", Value: "some notes text here with several words in it"},
			},
		})
	}
	m := New(Options{
		Now:      func() time.Time { return now },
		Settings: platform.Settings{Theme: "macchiato", Appearance: "classic"},
	})
	m.width, m.height = 160, 45
	m.ws.Open(db)
	m.normalize()
	return m
}

func TestSidebarCountsMatchFilteredEntries(t *testing.T) {
	m := New(Options{})
	db := &vault.Database{
		Path:              "/tmp/counts.kdbx",
		RootUUID:          "root",
		RecycleBinEnabled: true,
		RecycleBinUUID:    "bin",
		Groups: []vault.Group{
			{UUID: "root", Name: "Root", SearchEnabled: true},
			{UUID: "work", ParentUUID: "root", Name: "Work", SearchEnabled: true},
			{UUID: "bin", ParentUUID: "root", Name: "Recycle Bin", Recycled: true, SearchEnabled: true},
			{UUID: "old", ParentUUID: "bin", Name: "Old", Recycled: true, SearchEnabled: true},
		},
		Entries: []vault.Entry{
			{UUID: "a", GroupUUID: "root", Fields: []vault.Field{{Name: "Title", Value: "A"}}, Tags: []string{"work", "Favorite"}},
			{UUID: "b", GroupUUID: "work", Fields: []vault.Field{{Name: "Title", Value: "B"}}, Tags: []string{" work "}},
			{UUID: "c", GroupUUID: "work", Recycled: true, Fields: []vault.Field{{Name: "Title", Value: "C"}}},
			{UUID: "d", GroupUUID: "work", Fields: []vault.Field{{Name: "Title", Value: "D"}}, Tags: []string{"work", "work"}},
		},
	}
	m.ws.Open(db)
	m.normalize()
	counts := m.navCounts()
	if len(m.navigation()) == 0 {
		t.Fatal("navigation is empty")
	}
	for _, item := range m.navigation() {
		if got, want := counts[item.key], len(m.entriesFor(item, "")); got != want {
			t.Fatalf("count for %q: got %d, want %d", item.key, got, want)
		}
	}
}

func BenchmarkNavLinesLargeVault(b *testing.B) {
	m := largeModel(2000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.navLines(36, 40, true)
	}
}

func BenchmarkViewLargeVault(b *testing.B) {
	m := largeModel(2000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func TestEntryListCacheReusesUntilInvalidated(t *testing.T) {
	m := New(Options{})
	m.ws.Open(fixture("/tmp/cache-reuse.kdbx"))
	m.normalize()
	first := m.entries()
	second := m.entries()
	if len(first) == 0 || len(first) != len(second) || &first[0] != &second[0] {
		t.Fatal("repeated entry list reads did not reuse the cache")
	}
	m.ws.ActiveSession().Database().Entries[0].Fields[0].Value = "Updated Title"
	m.invalidateDataCaches()
	updated := m.entries()
	if len(updated) == 0 || &updated[0] == &first[0] || updated[0].Get("Title") != "Updated Title" {
		t.Fatal("invalidated entry list cache was not rebuilt")
	}
}

func TestSelectedEntryReadsLiveFields(t *testing.T) {
	m := New(Options{})
	db := fixture("/tmp/live-selected.kdbx")
	m.ws.Open(db)
	m.width, m.height = 120, 35
	m.normalize()
	_ = m.View()
	db.Entries[0].Fields[0].Value = "Live Title"
	got := m.selected()
	if got == nil || got.Get("Title") != "Live Title" {
		t.Fatalf("selected entry kept a stale copy: %#v", got)
	}
}

func BenchmarkUpdateLargeVault(b *testing.B) {
	m := largeModel(2000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.Update(struct{}{})
	}
}

func TestSearchCacheSurvivesUnrelatedUpdates(t *testing.T) {
	m := New(Options{})
	m.ws.Open(fixture("/tmp/search-cache-updates.kdbx"))
	m.normalize()
	m.ws.ActiveView().Query = "alice"
	m.refreshSearchCache()
	cache := m.searchCache
	if cache == nil {
		t.Fatal("search cache was not created")
	}
	m.Update(struct{}{})
	if m.searchCache != cache {
		t.Fatal("unrelated update invalidated the search cache")
	}
}

func TestNormalizeRefreshesSearchCacheForNewQuery(t *testing.T) {
	m := New(Options{})
	m.ws.Open(fixture("/tmp/search-cache-norm.kdbx"))
	m.normalize()
	v := m.ws.ActiveView()
	v.Query = "alice"
	m.normalize()
	if m.searchCache == nil || m.searchCache.key != "all\x00alice" {
		t.Fatalf("normalize did not cache the search: %#v", m.searchCache)
	}
	if got := m.entries(); len(got) != 1 || got[0].UUID != "a" {
		t.Fatalf("alice search = %#v", got)
	}
	v.Query = "Beta"
	m.normalize()
	if m.searchCache == nil || m.searchCache.key != "all\x00Beta" {
		t.Fatalf("query change did not replace the cache: %#v", m.searchCache)
	}
	if got := m.entries(); len(got) != 1 || got[0].UUID != "b" {
		t.Fatalf("Beta search = %#v", got)
	}
}

func BenchmarkSearchLargeVault(b *testing.B) {
	m := largeModel(5000)
	nav := m.currentNav()
	if got := m.filterEntries(nav, "entry"); len(got) == 0 {
		b.Fatal("warm search returned no entries")
	}
	queries := []string{"entry 42", "entry 7", "user12", "site9", "title 5"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.searchCache = nil
		_ = m.filterEntries(nav, queries[i%len(queries)])
	}
}

func TestDetailLayoutCacheInvalidatesOnFieldAndFocusChanges(t *testing.T) {
	m := New(Options{})
	m.ws.Open(fixture("/tmp/detail-cache.kdbx"))
	m.width, m.height = 120, 35
	m.normalize()
	plain, _ := m.detailLayout(50)
	again, _ := m.detailLayout(50)
	if len(plain) == 0 || len(plain) != len(again) || &plain[0] != &again[0] {
		t.Fatal("unchanged detail layout did not reuse cached lines")
	}
	v := m.ws.ActiveView()
	v.Focus = 2
	v.FieldIndex = 0
	focused, _ := m.detailLayout(50)
	if strings.Join(focused, "\n") == strings.Join(plain, "\n") {
		t.Fatal("detail cache ignored focus change")
	}
	m.ws.ActiveSession().Database().Entries[0].Fields[0].Value = "Changed Title"
	updated, _ := m.detailLayout(50)
	if !strings.Contains(strings.Join(updated, "\n"), "Changed Title") {
		t.Fatal("detail layout cache did not notice a field change")
	}
}

func BenchmarkDetailLayoutLargeVault(b *testing.B) {
	m := largeModel(2000)
	m.ws.ActiveView().Focus = 2
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.detailLayout(60)
	}
}
