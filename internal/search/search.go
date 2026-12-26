package search

import (
	"errors"
	"sort"
	"strings"
	"unicode"
)

const (
	maxQueryBytes = 4096
	maxTerms      = 64
)

var ErrInvalidQuery = errors.New("invalid search query")

// Document contains only fields that the caller has decided are safe to
// search. Passwords and protected values are intentionally absent.
type Document struct {
	ID       string
	Title    string
	Username string
	URL      string
	Notes    string
	Group    string
	Tags     []string
}

type Result struct {
	ID    string
	Score int
}

type field uint8

const (
	fieldAny field = iota
	fieldTitle
	fieldUsername
	fieldURL
	fieldNotes
	fieldTag
	fieldGroup
)

type term struct {
	value    []rune
	lower    []rune
	field    field
	negative bool
	phrase   bool
}

// Find parses query and returns matching documents in descending relevance
// order. Equal scores retain the input order.
func Find(query string, docs []Document) ([]Result, error) {
	terms, err := parse(query)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(docs))
	if len(terms) == 0 {
		for _, doc := range docs {
			results = append(results, Result{ID: doc.ID})
		}
		return results, nil
	}
	exactTitle := exactTitleRunes(terms)
	var scratch docScratch
	for i := range docs {
		doc := &docs[i]
		var lowered docLowered
		score, matched := scoreDocument(doc, terms, &scratch, &lowered, exactTitle)
		if matched {
			results = append(results, Result{ID: doc.ID, Score: score})
		}
	}
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	return results, nil
}

// Positions returns rune offsets to highlight for positive query terms that
// apply to fieldName. It does not return ANSI escapes or byte offsets.
func Positions(query, fieldName, text string) []int {
	terms, err := parse(query)
	if err != nil {
		return nil
	}
	wanted, ok := parseField(fieldName)
	if !ok {
		return nil
	}
	fieldRunes := lowerRunes([]rune(text))
	positions := make(map[int]struct{})
	for _, t := range terms {
		if t.negative || (t.field != fieldAny && t.field != wanted) {
			continue
		}
		if wanted == fieldAny {
			continue
		}
		queryRunes := t.lower
		if found := substringPositions(fieldRunes, queryRunes); len(found) > 0 {
			for _, pos := range found {
				positions[pos] = struct{}{}
			}
			continue
		}
		if wanted == fieldTitle && !t.phrase {
			for _, pos := range subsequencePositions(fieldRunes, queryRunes) {
				positions[pos] = struct{}{}
			}
		}
	}
	out := make([]int, 0, len(positions))
	for pos := range positions {
		out = append(out, pos)
	}
	sort.Ints(out)
	return out
}

func parse(query string) ([]term, error) {
	if len(query) > maxQueryBytes {
		return nil, ErrInvalidQuery
	}
	runes := []rune(query)
	terms := make([]term, 0, 8)
	for i := 0; i < len(runes); {
		for i < len(runes) && unicode.IsSpace(runes[i]) {
			i++
		}
		if i == len(runes) {
			break
		}
		negative := false
		if runes[i] == '-' {
			negative = true
			i++
			if i == len(runes) || unicode.IsSpace(runes[i]) {
				return nil, ErrInvalidQuery
			}
		}

		f := fieldAny
		if colon := nextQualifierColon(runes, i); colon >= 0 {
			name := string(runes[i:colon])
			parsed, ok := parseField(name)
			if !ok {
				if isURLScheme(runes, i, colon) {
					// A bare URL is a normal unqualified term, not a field selector.
				} else {
					return nil, ErrInvalidQuery
				}
			} else {
				f = parsed
				i = colon + 1
				if i == len(runes) || unicode.IsSpace(runes[i]) {
					return nil, ErrInvalidQuery
				}
			}
		}

		value, phrase, next, ok := parseValue(runes, i)
		if !ok || len(value) == 0 {
			return nil, ErrInvalidQuery
		}
		i = next
		terms = append(terms, term{value: value, lower: lowerRunes(value), field: f, negative: negative, phrase: phrase})
		if len(terms) > maxTerms {
			return nil, ErrInvalidQuery
		}
	}
	return terms, nil
}

func nextQualifierColon(runes []rune, start int) int {
	for i := start; i < len(runes); i++ {
		if unicode.IsSpace(runes[i]) || runes[i] == '"' {
			return -1
		}
		if runes[i] == ':' {
			return i
		}
	}
	return -1
}

func parseValue(runes []rune, start int) ([]rune, bool, int, bool) {
	if start >= len(runes) {
		return nil, false, start, false
	}
	if runes[start] == '"' {
		var value []rune
		for i := start + 1; i < len(runes); i++ {
			switch runes[i] {
			case '"':
				next := i + 1
				if next < len(runes) && !unicode.IsSpace(runes[next]) {
					return nil, false, next, false
				}
				return value, true, next, true
			case '\\':
				if i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\') {
					i++
					value = append(value, runes[i])
				} else {
					value = append(value, runes[i])
				}
			default:
				value = append(value, runes[i])
			}
		}
		return nil, false, len(runes), false
	}
	startValue := start
	for start < len(runes) && !unicode.IsSpace(runes[start]) {
		if runes[start] == '"' {
			return nil, false, start, false
		}
		start++
	}
	return runes[startValue:start], false, start, start > startValue
}

func parseField(name string) (field, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "title":
		return fieldTitle, true
	case "user", "username":
		return fieldUsername, true
	case "url":
		return fieldURL, true
	case "notes":
		return fieldNotes, true
	case "tag", "tags":
		return fieldTag, true
	case "group":
		return fieldGroup, true
	default:
		return fieldAny, false
	}
}

func isURLScheme(runes []rune, start, colon int) bool {
	return colon-start > 0 && colon+2 < len(runes) && runes[colon+1] == '/' && runes[colon+2] == '/'
}

// docScratch holds reusable lowered rune buffers for one Find call. Each
// buffer is overwritten for the next document so querying never allocates per
// document.
type docScratch struct {
	title, username, url, notes, group, tag []rune
}

type docLowered struct {
	titleSet, usernameSet, urlSet, notesSet, groupSet bool
}

func lowerStringInto(dst []rune, value string) []rune {
	dst = dst[:0]
	for _, r := range value {
		dst = append(dst, unicode.ToLower(r))
	}
	return dst
}

func (s *docScratch) titleRunes(d *Document, lowered *docLowered) []rune {
	if !lowered.titleSet {
		s.title = lowerStringInto(s.title, d.Title)
		lowered.titleSet = true
	}
	return s.title
}

func (s *docScratch) usernameRunes(d *Document, lowered *docLowered) []rune {
	if !lowered.usernameSet {
		s.username = lowerStringInto(s.username, d.Username)
		lowered.usernameSet = true
	}
	return s.username
}

func (s *docScratch) urlRunes(d *Document, lowered *docLowered) []rune {
	if !lowered.urlSet {
		s.url = lowerStringInto(s.url, d.URL)
		lowered.urlSet = true
	}
	return s.url
}

func (s *docScratch) groupRunes(d *Document, lowered *docLowered) []rune {
	if !lowered.groupSet {
		s.group = lowerStringInto(s.group, d.Group)
		lowered.groupSet = true
	}
	return s.group
}

func (s *docScratch) notesRunes(d *Document, lowered *docLowered) []rune {
	if !lowered.notesSet {
		s.notes = lowerStringInto(s.notes, d.Notes)
		lowered.notesSet = true
	}
	return s.notes
}

func (s *docScratch) tagRunes(value string) []rune {
	s.tag = lowerStringInto(s.tag, value)
	return s.tag
}

func scoreDocument(doc *Document, terms []term, scratch *docScratch, lowered *docLowered, exactTitle []rune) (int, bool) {
	score := 0
	for _, t := range terms {
		termScore, matched := matchTerm(doc, t, scratch, lowered)
		if t.negative {
			if matched {
				return 0, false
			}
			continue
		}
		if !matched {
			return 0, false
		}
		score += termScore
	}
	if exactTitle != nil && equalRunes(scratch.titleRunes(doc, lowered), exactTitle) {
		score += 10000
	}
	return score, true
}

func exactTitleRunes(terms []term) []rune {
	var expected []rune
	for _, t := range terms {
		if t.negative {
			continue
		}
		if t.field != fieldAny && t.field != fieldTitle {
			return nil
		}
		if expected != nil {
			expected = append(expected, ' ')
		} else {
			expected = []rune{}
		}
		expected = append(expected, t.lower...)
	}
	return expected
}

func matchTerm(doc *Document, t term, scratch *docScratch, lowered *docLowered) (int, bool) {
	if t.field == fieldAny || t.field == fieldTitle {
		if score, ok := titleScore(scratch.titleRunes(doc, lowered), t.lower, t.phrase); ok {
			if t.field == fieldTitle || t.field == fieldAny {
				return score, true
			}
		}
	}
	if t.field == fieldTitle {
		return 0, false
	}
	best := 0
	matched := false
	matchText := func(value []rune, base int) {
		if ok, position := hasSubstringRunes(value, t.lower); ok {
			s := base - minInt(position, base/4)
			if !matched || s > best {
				best, matched = s, true
			}
		}
	}
	if t.field == fieldAny || t.field == fieldUsername {
		matchText(scratch.usernameRunes(doc, lowered), 400)
	}
	if t.field == fieldAny || t.field == fieldURL {
		matchText(scratch.urlRunes(doc, lowered), 400)
	}
	if t.field == fieldAny || t.field == fieldTag {
		for _, tag := range doc.Tags {
			matchText(scratch.tagRunes(tag), 400)
		}
	}
	if t.field == fieldAny || t.field == fieldGroup {
		matchText(scratch.groupRunes(doc, lowered), 400)
	}
	if t.field == fieldAny || t.field == fieldNotes {
		matchText(scratch.notesRunes(doc, lowered), 200)
	}
	return best, matched
}

func titleScore(textRunes, queryRunes []rune, phrase bool) (int, bool) {
	if len(queryRunes) == 0 {
		return 0, false
	}
	if equalRunes(textRunes, queryRunes) {
		return 1000, true
	}
	if hasPrefixRunes(textRunes, queryRunes) {
		return 800, true
	}
	if pos := wordPrefixPosition(textRunes, queryRunes); pos >= 0 {
		return 700 - minInt(pos, 49), true
	}
	if ok, position := hasSubstringRunes(textRunes, queryRunes); ok {
		return 650 - minInt(position, 49), true
	}
	if positions := subsequencePositions(textRunes, queryRunes); len(positions) > 0 && !phrase {
		gaps := positions[len(positions)-1] - positions[0] + 1 - len(positions)
		return 600 - minInt(gaps, 100), true
	}
	return 0, false
}

func wordPrefixPosition(text, query []rune) int {
	for i := range text {
		if i > 0 && (unicode.IsLetter(text[i-1]) || unicode.IsDigit(text[i-1])) {
			continue
		}
		if hasPrefixRunes(text[i:], query) {
			return i
		}
	}
	return -1
}

func hasSubstringRunes(text, query []rune) (bool, int) {
	if len(query) == 0 || len(query) > len(text) {
		return false, -1
	}
	for i := 0; i <= len(text)-len(query); i++ {
		if equalRunes(text[i:i+len(query)], query) {
			return true, i
		}
	}
	return false, -1
}

func substringPositions(text, query []rune) []int {
	if len(query) == 0 || len(query) > len(text) {
		return nil
	}
	var positions []int
	for i := 0; i <= len(text)-len(query); i++ {
		if equalRunes(text[i:i+len(query)], query) {
			for j := range query {
				positions = append(positions, i+j)
			}
		}
	}
	return positions
}

func subsequencePositions(text, query []rune) []int {
	if len(query) == 0 {
		return nil
	}
	positions := make([]int, 0, len(query))
	needle := 0
	for i, r := range text {
		if r == query[needle] {
			positions = append(positions, i)
			needle++
			if needle == len(query) {
				return positions
			}
		}
	}
	return nil
}

func lowerRunes(runes []rune) []rune {
	lowered := make([]rune, len(runes))
	for i, r := range runes {
		lowered[i] = unicode.ToLower(r)
	}
	return lowered
}

func equalRunes(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalFoldRunes(a, b []rune) bool {
	return equalRunes(lowerRunes(a), lowerRunes(b))
}

func hasPrefixRunes(a, b []rune) bool {
	return len(b) <= len(a) && equalRunes(a[:len(b)], b)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
