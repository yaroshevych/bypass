package search

import (
	"fmt"
	"testing"
)

func BenchmarkFindLargeDocumentSet(b *testing.B) {
	docs := make([]Document, 5000)
	for i := range docs {
		docs[i] = Document{
			ID:       fmt.Sprintf("e%d", i),
			Title:    fmt.Sprintf("Entry Title %d with some longer text", i),
			Username: fmt.Sprintf("user%d@example.test", i),
			URL:      fmt.Sprintf("https://site%d.example.test/login", i),
			Notes:    "some notes text here with several words in it",
			Group:    "/Root/Group/",
			Tags:     []string{"work", "personal"},
		}
	}
	queries := []string{"entry 42", "entry 7", "user12", "site9", "title 5"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Find(queries[i%len(queries)], docs); err != nil {
			b.Fatal(err)
		}
	}
}
