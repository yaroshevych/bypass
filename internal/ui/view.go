package ui

import (
	"fmt"
	"hash/maphash"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	runpkg "bypass/internal/run"
	dialogrender "bypass/internal/ui/dialog"
	"bypass/internal/vault"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// safe prevents vault text or filenames from injecting terminal control sequences.
func safe(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = ansi.Truncate(s, width, "")
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

func fitRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = ansi.Truncate(s, width, "…")
	return strings.Repeat(" ", max(0, width-lipgloss.Width(s))) + s
}

func displayVaultPath(path, home string) string {
	if path == "" || home == "" || !filepath.IsAbs(path) || !filepath.IsAbs(home) {
		return safe(path)
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return safe(path)
	}
	if rel == "." {
		return "~"
	}
	return safe(filepath.Join("~", rel))
}

func (m *Model) View() string {
	w, h := max(1, m.width), max(1, m.height)
	styles := m.colors()
	primary := styles.primary
	var lines []string
	modal := false
	if m.activeLayer() == layerTiny {
		message := []string{
			"Terminal too small",
			fmt.Sprintf("Need %dx%d; current %dx%d", minimumTerminalWidth, minimumTerminalHeight, m.width, m.height),
			"Resize to continue",
		}
		lines = make([]string, max(0, (h-len(message))/2))
		for _, line := range message {
			left := max(0, (w-lipgloss.Width(line))/2)
			lines = append(lines, strings.Repeat(" ", left)+line)
		}
	} else if advanced, ok := m.advancedScreen(); ok {
		lines = advanced
		modal = true
	} else if m.screen == chooseFile {
		lines = m.pickerLines()
		modal = true
	} else if m.screen == unlock {
		lines = m.unlockLines()
		modal = true
	} else if m.ws.ActiveSession() == nil {
		lines = m.welcomeLines()
		modal = true
	} else {
		lines = m.workspaceLines()
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i := range lines {
		lines[i] = fit(lines[i], w)
	}
	view := primary.Render(strings.Join(lines, "\n"))
	if !modal {
		colors := m.colorsForTheme(m.settings.Theme)
		view = restoreThemeResets(view, colors.primary, colors.background)
	}
	if m.previewMarker != "" && m.activeLayer() == layerExtras {
		i := strings.LastIndex(view, "\n")
		view = view[:i+1] + m.previewMarker + view[i+1:]
	}
	return view
}

func restoreThemeResets(text, foreground, background string) string {
	parse := func(hex string) []string {
		value := strings.TrimPrefix(hex, "#")
		if len(value) != 6 {
			return []string{"0", "0", "0"}
		}
		channels := make([]string, 3)
		for i := range channels {
			v, err := strconv.ParseInt(value[i*2:i*2+2], 16, 32)
			if err != nil {
				return []string{"0", "0", "0"}
			}
			channels[i] = strconv.FormatInt(v, 10)
		}
		return channels
	}
	fg, bg := parse(foreground), parse(background)
	restoreFG := []string{"38", "2", fg[0], fg[1], fg[2]}
	restoreBG := []string{"48", "2", bg[0], bg[1], bg[2]}
	profile := lipgloss.ColorProfile()
	if profile == termenv.ANSI256 || profile == termenv.ANSI {
		restoreFG = strings.Split(profile.Color(string(paletteColor(foreground))).Sequence(false), ";")
		restoreBG = strings.Split(profile.Color(string(paletteColor(background))).Sequence(true), ";")
	}
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '\x1b' || i+1 >= len(text) || text[i+1] != '[' {
			out.WriteByte(text[i])
			i++
			continue
		}
		end := strings.IndexByte(text[i+2:], 'm')
		if end < 0 {
			out.WriteByte(text[i])
			i++
			continue
		}
		end += i + 2
		params := strings.Split(text[i+2:end], ";")
		if len(params) == 1 && params[0] == "" {
			params[0] = "0"
		}
		var repaired []string
		for i := 0; i < len(params); i++ {
			param := params[i]
			if (param == "38" || param == "48") && i+1 < len(params) {
				componentCount := 0
				switch params[i+1] {
				case "2":
					componentCount = 3
				case "5":
					componentCount = 1
				}
				if componentCount > 0 && i+1+componentCount < len(params) {
					repaired = append(repaired, params[i:i+2+componentCount]...)
					i += 1 + componentCount
					continue
				}
			}
			switch param {
			case "0":
				repaired = append(repaired, "0")
				repaired = append(repaired, restoreFG...)
				repaired = append(repaired, restoreBG...)
			case "39":
				repaired = append(repaired, restoreFG...)
			case "49":
				repaired = append(repaired, restoreBG...)
			default:
				repaired = append(repaired, param)
			}
		}
		out.WriteString("\x1b[")
		out.WriteString(strings.Join(repaired, ";"))
		out.WriteByte('m')
		i = end + 1
	}
	return out.String()
}

func (m *Model) welcomeBody() ([]string, []int, string) {
	compact := m.compactAppearance()
	headerIndent := " "
	rows := make([]listComponentRow, 0, m.landingBodyRows())
	rows = append(rows, listComponentRow{kind: listComponentItem, item: -1, text: m.colors().secondary.Render(" Modern, KeePass-compatible secrets manager")})
	rows = append(rows, listComponentRow{kind: listComponentSpacer, item: -1})
	recentCount := m.landingRecentCount()
	if recentCount > 0 {
		rows = append(rows, listComponentRow{kind: listComponentHeader, item: -1, text: headerIndent + "RECENT ", divider: true})
		for i := 0; i < recentCount; i++ {
			name := safe(vaultLabel(m.recent[i])) + " · " + safe(filepath.Dir(m.recent[i]))
			if !compact {
				name = " " + name
			}
			rows = append(rows, listComponentRow{
				kind: listComponentItem, item: i, text: name, selected: m.landingFocus == i,
				activeFill: true, pillSelected: true,
			})
		}
		rows = append(rows, listComponentRow{kind: listComponentSpacer, item: -1})
	}
	rows = append(rows, listComponentRow{kind: listComponentHeader, item: -1, text: headerIndent + "VAULTS ", divider: true})
	openFocus := recentCount
	openLabel, openShortcut := "Open", keyOpenVault
	createLabel, createShortcut := "Create", keyNewVault
	if !compact {
		openLabel, openShortcut = " Open", keyOpenVault+" "
		createLabel, createShortcut = " Create", keyNewVault+" "
	}
	rows = append(rows, listComponentRow{kind: listComponentItem, item: openFocus, text: openLabel, right: openShortcut, selected: m.landingFocus == openFocus, activeFill: true, pillSelected: true})
	if m.canCreateVault() {
		createFocus := openFocus + 1
		rows = append(rows, listComponentRow{kind: listComponentItem, item: createFocus, text: createLabel, right: createShortcut, selected: m.landingFocus == createFocus, activeFill: true, pillSelected: true})
	}
	component := m.renderListComponent(rows, listComponentOptions{
		width: max(1, min(m.width-6, 82)-4), compact: compact, ascii: m.settings.ASCII, focused: true, sidebar: true,
	})
	body := make([]string, 0, len(component))
	targets := make([]int, 0, len(component))
	for _, row := range component {
		body = append(body, row.text)
		targets = append(targets, row.item)
	}
	statusBar := ""
	if m.landingFocus < recentCount {
		statusBar = m.recentRemovalStatusBar()
	}
	return body, targets, statusBar
}

func (m *Model) welcomeLines() []string {
	opts, _ := m.welcomeOptions()
	opts.Backdrop = make([]string, m.height)
	lines := dialogrender.Render(opts)
	theme := m.colorsForTheme(m.settings.Theme)
	if len(lines) > 0 {
		lines[len(lines)-1] = m.footerLine("", "q quit")
	}
	for i := range lines {
		lines[i] = restoreThemeResets(lines[i], theme.primary, theme.background)
	}
	return lines
}

func (m *Model) welcomeOptions() (dialogrender.Options, []int) {
	body, targets, status := m.welcomeBody()
	opts := m.dialogOptions()
	opts.Title = "Bypass - Secrets Manager"
	opts.Body, opts.BodyRows, opts.StatusBar, opts.Width = body, m.landingBodyRows(), status, min(m.width-6, 82)
	opts.Error = safe(m.notice)
	opts.BodyRows += m.welcomeNoticeRows()
	return opts, targets
}

func (m *Model) welcomeNoticeRows() int {
	if m.notice == "" {
		return 0
	}
	width := min(m.width-6, 82) - 6
	if m.smallDialogScreen() {
		width = m.width - 2
	}
	return len(dialogrender.WrapMessage(m.notice, max(1, width))) + 1
}

func (m *Model) recentRemovalStatusBar() string {
	statusBar := "delete remove recent"
	if m.compactAppearance() {
		statusBar += "  "
	} else {
		statusBar += " "
	}
	return statusBar
}

func (m *Model) landingBodyRows() int {
	contentRows := 1 + 1 + 1 + 1 // Tagline, spacing, VAULTS heading, and Open action.
	if m.canCreateVault() {
		contentRows++
	}
	if count := m.landingRecentCount(); count > 0 {
		contentRows += count + 2 // RECENT heading, entries, and section spacing.
	}
	return min(m.landingMaxBodyRows(), contentRows+1) // Keep one status-bar row reserved.
}

func (m *Model) landingRecentCount() int {
	if len(m.recent) == 0 {
		return 0
	}
	actions := 1
	if m.canCreateVault() {
		actions++
	}
	available := m.landingMaxBodyRows() - m.welcomeNoticeRows() - actions - 6 // Tagline, spacing, status row, both headings, and section spacing.
	return min(5, min(len(m.recent), max(0, available)))
}

func (m *Model) landingMaxBodyRows() int {
	return min(11, max(1, m.height-4))
}

func (m *Model) landingMaxFocus() int {
	maxFocus := m.landingRecentCount()
	if m.canCreateVault() {
		maxFocus++
	}
	return maxFocus
}

func (m *Model) activateLandingFocus() tea.Cmd {
	recentCount := m.landingRecentCount()
	if m.landingFocus < recentCount {
		m.beginUnlock(m.recent[m.landingFocus])
		return nil
	}
	if m.landingFocus == recentCount {
		return m.openPicker()
	}
	if m.canCreateVault() && m.landingFocus == recentCount+1 {
		return m.openCreateVault()
	}
	return nil
}

func (m *Model) workspaceLines() []string {
	styles := m.colors()
	accent, secondary, active := styles.accent, styles.secondary, styles.active
	s := m.ws.ActiveSession()
	w := m.width
	name := safe(filepath.Base(s.Path))
	status := "Read only"
	if !s.ReadOnly {
		status = "Unlocked"
	}
	if s.Database() == nil {
		status = "Vault locked"
	}
	right := status
	if s.Database() != nil {
		right = fmt.Sprintf("%d entries · shift+l lock", len(s.Database().Entries))
		if s.Stale {
			right = "Changed externally · ctrl+r reload · shift+l lock"
		}
	}
	compact := m.compactAppearance()
	lines := []string{accent.Render(fit("  "+name, max(0, w-lipgloss.Width(right)))) + secondary.Render(right)}
	if !compact {
		lines = append(lines, m.tabRule(w, true))
	}
	var tabs []string
	viewIndexes := m.visibleTabIndexes()
	activeTabIndex := 0
	for i, viewIndex := range viewIndexes {
		if viewIndex == m.ws.Active {
			activeTabIndex = i
			break
		}
	}
	labels := m.tabLabels()
	if m.canAddTab() {
		labels = append(labels, "+")
	}
	for _, span := range m.tabSpans() {
		label := labels[span.Index]
		if !compact && span.Index == len(viewIndexes) {
			label = " + "
		}
		if compact {
			if span.Index == activeTabIndex {
				if m.settings.ASCII {
					label = "[ " + label + " ]"
				} else if m.smallDialogScreenOrClassic() {
					label = "█ " + label + " █"
				} else {
					label = " " + label + " "
				}
			} else {
				label = " " + label + " "
			}
		} else {
			label = strings.ToUpper(label)
		}
		label = fit(label, span.End-span.Start)
		if span.Index == activeTabIndex {
			if compact {
				style := active
				if m.tabHovered && m.hoverTab == span.Index {
					style = style.Foreground(styles.accent.GetForeground())
				}
				if !m.settings.ASCII {
					label = renderPill(labels[span.Index], span.End-span.Start, style, styles.inactive, styles.squareEdges)
				} else {
					label = style.Render(label)
				}
			} else {
				label = styles.accent.Render(label)
			}
		} else {
			if compact {
				style := styles.inactive
				if m.tabHovered && m.hoverTab == span.Index {
					style = style.Foreground(styles.accent.GetForeground()).Bold(true)
				}
				label = style.Render(label)
			} else {
				style := styles.primary.Bold(true)
				if m.tabHovered && m.hoverTab == span.Index {
					style = style.Foreground(styles.accent.GetForeground())
				}
				label = style.Render(label)
			}
		}
		tabs = append(tabs, label)
	}
	separator := styles.divider.Render("│")
	if compact {
		separator = styles.inactive.Render(" ")
	}
	tabLine := strings.Join(tabs, separator)
	if !compact && !m.canAddTab() && len(tabs) > 0 {
		tabLine += separator
	}
	if compact && !m.settings.ASCII {
		edge := styles.primary.Foreground(styles.inactive.GetBackground())
		tabLine = edge.Render(styles.leftEdge()) + tabLine + edge.Render(styles.rightEdge())
	}
	lines = append(lines, fit(tabLine, w))
	if !compact {
		lines = append(lines, m.tabRule(w, false))
	}
	if s.Database() == nil {
		home, _ := os.UserHomeDir()
		lines = append(lines, "", accent.Render("  Vault locked"), secondary.Render("  "+displayVaultPath(s.Path, home)), "", secondary.Render("  enter to unlock"), secondary.Render("  o open another vault"))
		footerHeight := 1
		for len(lines) < m.height-footerHeight {
			lines = append(lines, "")
		}
		return append(lines, m.footerLine("", "enter unlock · ctrl+w close tab · q quit"))
	}
	l := m.layout()
	if !compact {
		lines[l.BodyY-1] = m.workspaceTopRule(l)
	}
	lines = append(lines, m.layoutBody(l)...)
	footer := m.footerText()
	if status := m.clipboardStatus(); status != "" {
		footer += " · " + status
	}
	noticeLines := m.noticeOverflowLines()
	if m.notice != "" && len(noticeLines) == 0 {
		footer += " · " + m.notice
	}
	for _, line := range noticeLines {
		lines = append(lines, m.colors().secondary.Render(fit(" "+line, m.width)))
	}
	if m.writing {
		footer += " · Working…"
	}
	contextual := m.footerContext()
	if m.notice != "" || m.clipboardStatus() != "" {
		available := m.width - lipgloss.Width(m.footerBadge()) - 1 - lipgloss.Width(strings.TrimSpace(footer)) - 2
		if lipgloss.Width(contextual) > available {
			var keys []string
			for _, hint := range strings.Split(contextual, " · ") {
				if words := strings.Fields(hint); len(words) > 0 {
					keys = append(keys, words[0])
				}
			}
			contextual = strings.Join(keys, " · ")
			if lipgloss.Width(contextual) > available {
				contextual = ""
			}
		}
	}
	footerLine := m.footerLine(footer, contextual)
	if m.searching {
		footerLine = m.searchFooterLine(footer, contextual, false)
	} else if v := m.ws.ActiveView(); v != nil && v.Query != "" {
		footerLine = m.searchFooterLine(footer, contextual, true)
	}
	return append(lines, m.highlightFooterActions(footerLine))
}

type footerActionSpan struct {
	key        string
	start, end int
}

func (m *Model) footerActionSpans(line string) []footerActionSpan {
	plain := ansi.Strip(line)
	var spans []footerActionSpan
	add := func(label, key string, fromEnd bool) {
		index := strings.Index(plain, label)
		if fromEnd {
			index = strings.LastIndex(plain, label)
		}
		if index >= 0 {
			start := lipgloss.Width(plain[:index])
			spans = append(spans, footerActionSpan{key, start, start + lipgloss.Width(label)})
		}
	}
	if strings.Contains(plain, "bypass") {
		spans = append(spans, footerActionSpan{"settings", 0, lipgloss.Width(m.footerBadge())})
	}
	if !m.searching {
		if v := m.ws.ActiveView(); v != nil && v.Query == "" {
			add("/ filter", "/", false)
			add("ctrl+p commands", "ctrl+p", false)
		}
	}
	for _, hint := range strings.Split(m.footerContext(), " · ") {
		parts := strings.Fields(hint)
		if len(parts) > 0 {
			add(hint, parts[0], true)
		}
	}
	return spans
}

func (m *Model) highlightFooterActions(line string) string {
	for _, span := range m.footerActionSpans(line) {
		if span.key == m.footerHover {
			style := m.colors().inactive
			label := ansi.Strip(ansi.Cut(line, span.start, span.end))
			if span.key == "settings" {
				label = fit(" bypass ", span.end-span.start)
			}
			return ansi.Cut(line, 0, span.start) + style.Render(label) + ansi.Cut(line, span.end, m.width)
		}
	}
	return line
}

// noticeOverflowLines reserves dedicated rows when the footer cannot show a notice.
func (m *Model) noticeOverflowLines() []string {
	if m.notice == "" {
		return nil
	}
	text := m.footerText()
	if status := m.clipboardStatus(); status != "" {
		text += " · " + status
	}
	text += " · " + m.notice
	if m.writing {
		text += " · Working…"
	}
	if lipgloss.Width(m.footerBadge())+1+lipgloss.Width(text) <= m.width {
		return nil
	}
	width := max(1, m.width-2)
	lines := wrappedTextLines(m.notice, width)
	// Leave space for the workspace header, at least one content row, and footer.
	header := 4
	if m.compactAppearance() {
		header = 2
	}
	limit := max(1, min(3, m.height-header-2))
	if len(lines) > limit {
		lines = lines[:limit]
		lines[limit-1] = ansi.Truncate(lines[limit-1]+"…", width, "…")
	}
	return lines
}

func (m *Model) paneRule(layout viewLayout, top bool) string {
	horizontal, junction := '─', '┴'
	if top {
		junction = '┬'
	}
	if m.settings.ASCII {
		horizontal, junction = '-', '+'
	}
	line := []rune(strings.Repeat(string(horizontal), max(0, m.width)))
	for i, pane := range layout.Panes {
		if x := pane.X + pane.Width; i < len(layout.Panes)-1 && x >= 0 && x < len(line) {
			line[x] = junction
		}
	}
	return m.colors().divider.Render(string(line))
}

func (m *Model) tabRule(width int, top bool) string {
	horizontal, junction := '─', '┬'
	if !top {
		junction = '┴'
	}
	if m.settings.ASCII {
		horizontal, junction = '-', '+'
	}
	line := []rune(strings.Repeat(string(horizontal), max(0, width)))
	spans := m.tabSpans()
	lastDivider := len(spans) - 1
	if m.canAddTab() {
		lastDivider-- // The final visible span is the + tab, which has no trailing divider.
	}
	for i := 0; i <= lastDivider; i++ {
		if x := spans[i].End; x >= 0 && x < len(line) {
			line[x] = junction
		}
	}
	return m.colors().divider.Render(string(line))
}

func (m *Model) workspaceTopRule(layout viewLayout) string {
	line := []rune(ansi.Strip(m.paneRule(layout, true)))
	spans := m.tabSpans()
	lastDivider := len(spans) - 1
	if m.canAddTab() {
		lastDivider-- // The final visible span is the + tab, which has no trailing divider.
	}
	for i := 0; i <= lastDivider; i++ {
		span := spans[i]
		if x := span.End; x >= 0 && x < len(line) {
			if line[x] == '┬' {
				line[x] = '┼'
			} else if m.settings.ASCII {
				line[x] = '+'
			} else {
				line[x] = '┴'
			}
		}
	}
	return m.colors().divider.Render(string(line))
}

func (m *Model) footerBadge() string {
	c := m.colors()
	style := c.active.Foreground(c.primary.GetBackground()).Background(c.accent.GetForeground())
	badge := style.Render(" bypass ")
	if m.compactAppearance() {
		if m.settings.ASCII {
			badge = style.Render("[ bypass ]")
		} else {
			badge = renderPill("bypass", 10, style, c.primary, c.squareEdges)
		}
	}
	return badge
}

func (m *Model) footerBadgeJoinedTo(surface lipgloss.Style) string {
	c := m.colors()
	style := c.active.Foreground(c.primary.GetBackground()).Background(c.accent.GetForeground())
	if m.settings.ASCII {
		return m.footerBadge()
	}
	return renderPillWithRightSurface("bypass", 10, style, c.primary, surface, c.squareEdges)
}

func (m *Model) footerLine(text string, contextual ...string) string {
	return m.footerLineWithLeftStyle(text, m.colors().secondary, contextual...)
}

func (m *Model) searchFooterLine(text, contextual string, applied bool) string {
	c := m.colors()
	style := c.inactive
	if applied {
		style = c.primary.Bold(true).Background(c.inactive.GetBackground())
	}
	if m.compactAppearance() {
		label := strings.TrimSpace(text)
		var content string
		switch {
		case m.searching && len(m.query.text) == 0:
			content = c.inactive.Render("/ ") + c.active.Render("f") + c.inactive.Render("ilter ")
		case m.searching:
			content = m.searchInputContent()
		default:
			content = style.Render(label + " ")
		}
		width := lipgloss.Width(content) + 2 // one cell of inner padding per side plus caps
		edge := c.primary.Foreground(style.GetBackground())
		control := fit(edge.Render(c.leftEdge())+content+edge.Render(c.rightEdge()), width)
		badge := m.footerBadge() + " "
		if m.settings.ASCII {
			control = fit(style.Render("[")+content+style.Render("]"), width)
		} else {
			badge = m.footerBadgeJoinedTo(c.inactive) + c.inactive.Render(" ")
			control = fit(c.inactive.Render(" ")+content+edge.Render(c.rightEdge()), width)
		}
		left := badge + control
		if contextual != "" {
			left += " " + c.secondary.Render(lowercaseShortcutLabels(contextual))
		}
		return fit(ansi.Truncate(left, m.width, "…"), m.width)
	}
	if m.searching && len(m.query.text) == 0 {
		text = c.inactive.Render(" ") + c.inactive.Render("/ ") + c.active.Render("f") + c.inactive.Render("ilter") + c.inactive.Render(" ")
	} else if m.searching {
		text = c.inactive.Render(" ") + m.searchInputContent()
	} else {
		text = style.Render(" " + strings.TrimSpace(text) + " ")
	}
	left := m.footerBadge()
	left += text
	if contextual != "" {
		left += " " + c.secondary.Render(lowercaseShortcutLabels(contextual))
	}
	return fit(ansi.Truncate(left, m.width, "…"), m.width)
}

// searchInputContent renders the query with the cursor on its current character.
func (m *Model) searchInputContent() string {
	c := m.colors()
	cursor := min(max(0, m.query.cursor), len(m.query.text))
	before := safe(string(m.query.text[:cursor]))
	caret, after := " ", ""
	if cursor < len(m.query.text) {
		caret = safe(string(m.query.text[cursor]))
		after = safe(string(m.query.text[cursor+1:])) + " "
	}
	content := c.inactive.Render("/ "+before) + c.active.Render(caret) + c.inactive.Render(after)
	if session := m.ws.ActiveSession(); session != nil && (session.ReadOnly || session.Stale) {
		content += c.inactive.Render("· read only ")
	}
	return content
}

func (m *Model) footerLineWithLeftStyle(text string, leftStyle lipgloss.Style, contextual ...string) string {
	text = lowercaseShortcutLabels(text)
	c := m.colors()
	badge := m.footerBadge()
	gap := " "
	if strings.HasPrefix(strings.TrimSpace(text), "/ filter · ctrl+p commands") {
		if m.compactAppearance() {
			gap = "  "
		}
	}
	left := badge + gap + leftStyle.Render(strings.TrimSpace(text))
	if len(contextual) > 0 && contextual[0] != "" {
		right := c.secondary.Render(lowercaseShortcutLabels(contextual[0]))
		minimumLeft := lipgloss.Width(badge) + lipgloss.Width(gap) + lipgloss.Width("/ filter · ctrl+p commands")
		if status := m.clipboardStatus(); status != "" {
			minimumLeft += 3 + lipgloss.Width(status)
		}
		if m.width >= minimumLeft+lipgloss.Width(right)+2 {
			left = ansi.Truncate(left, m.width-lipgloss.Width(right)-2, "…")
		}
		gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
		if gap >= 2 {
			return left + strings.Repeat(" ", gap) + right
		}
	}
	return fit(left, m.width)
}

func (m *Model) layoutBody(layout viewLayout) []string {
	body := make([]string, max(0, layout.BodyHeight))
	if len(body) == 0 {
		return body
	}
	if layout.Mode == "tiny" || len(layout.Panes) == 0 {
		return body
	}
	styles := m.colors()
	if layout.Breadcrumb {
		body[0] = styles.secondary.Render(fit(m.layoutBreadcrumb(layout), m.width))
	}
	if layout.Zoomed && len(body) > 1 {
		rule := "─"
		if m.settings.ASCII {
			rule = "-"
		}
		body[1] = styles.divider.Render(strings.Repeat(rule, m.width))
	}
	contents := make([][]string, len(layout.Panes))
	for i, pane := range layout.Panes {
		focused := false
		if view := m.ws.ActiveView(); view != nil {
			focused = view.Focus == pane.Focus
		}
		switch pane.Focus {
		case 0:
			contents[i] = m.navLines(pane.Width, pane.Height, focused)
		case 1:
			contents[i] = m.entryLines(pane.Width, pane.Height, focused)
		case 2:
			if m.editor != nil {
				if m.editor.attachmentsOpen {
					contents[i] = m.editorAttachmentsDialog(pane.Width, pane.Height)
				} else if m.editor.customOpen {
					contents[i] = m.customFieldsDialog(pane.Width, pane.Height)
				} else {
					contents[i] = m.editor.renderAppearance(pane.Width, pane.Height, m.compactAppearance(), m.settings.ASCII)
				}
			} else {
				contents[i] = m.detailLines(pane.Width, pane.Height, focused)
			}
		}
	}
	startRow := 0
	if layout.Breadcrumb {
		startRow = 1
	}
	if layout.Zoomed {
		startRow = 2
	}
	for row := startRow; row < len(body); row++ {
		contentRow := row - startRow
		var parts []string
		for i, pane := range layout.Panes {
			line := ""
			if contentRow < len(contents[i]) {
				line = contents[i][contentRow]
			}
			parts = append(parts, fit(line, pane.Width))
		}
		sep := styles.divider.Render("│")
		if m.settings.ASCII {
			sep = styles.divider.Render("|")
		}
		var joined strings.Builder
		for i, part := range parts {
			if i > 0 {
				junction := sep
				right := ansi.Strip(part)
				leftRule := strings.HasSuffix(ansi.Strip(parts[i-1]), "─")
				rightRule := strings.TrimSpace(right) != "" && strings.Trim(right, "─") == ""
				if leftRule && rightRule {
					junction = styles.divider.Render("┼")
				} else if leftRule {
					junction = styles.divider.Render("┤")
				} else if rightRule {
					junction = styles.divider.Render("├")
				}
				if m.settings.ASCII && (strings.HasSuffix(ansi.Strip(parts[i-1]), "-") || rightRule) {
					junction = styles.divider.Render("+")
				}
				joined.WriteString(junction)
			}
			joined.WriteString(part)
		}
		body[row] = joined.String()
	}
	return body
}

func (m *Model) customFieldsDialog(width, height int) []string {
	opts, _ := m.customFieldsDialogOptions(width, height)
	return dialogrender.Render(opts)
}

func (m *Model) customFieldsDialogOptions(width, height int) (dialogrender.Options, []int) {
	e := m.editor
	baseEditor := *e
	baseEditor.customOpen = false
	backdrop := baseEditor.renderAppearance(width, height, m.compactAppearance(), m.settings.ASCII)

	outer := m.dialogOptions()
	outer.Mode, outer.Title, outer.Backdrop = dialogrender.Overlay, "Custom Fields", backdrop
	outer.Width, outer.ScreenWidth, outer.Height, outer.X, outer.Y = min(width-2, 58), width, height, -1, -1
	innerWidth := m.dialogInnerWidth(outer.Width)
	capacity := max(1, min(8, height-12))
	start, end := viewportRange(len(e.customFields), capacity, viewportOffset(e.customIndex, len(e.customFields), capacity, 0))
	rows := make([]listComponentRow, 0, end-start)
	for i := start; i < end; i++ {
		selected := !e.customEdit && i == e.customIndex
		shortcut := ""
		label := safe(e.customFields[i].Name)
		if selected {
			shortcut = "enter"
			if m.compactAppearance() {
				label = " " + label
				shortcut += " "
			}
		}
		rows = append(rows, listComponentRow{kind: listComponentItem, item: i, text: label, right: shortcut, selected: selected, activeFill: true, pillSelected: true, classicInset: true})
	}
	var outerTargets []int
	if len(rows) == 0 {
		outer.Body = []string{m.colors().secondary.Render(" No custom fields")}
		outerTargets = []int{-1}
	} else {
		outer.Body, outerTargets = listContent(m.renderListComponent(rows, listComponentOptions{width: innerWidth, compact: m.compactAppearance(), ascii: m.settings.ASCII, focused: !e.customEdit && e.customIndex < len(e.customFields), sidebar: true}))
	}
	actionFocus := -1
	if !e.customEdit && e.customIndex >= len(e.customFields) {
		actionFocus = e.customIndex - len(e.customFields)
	}
	for i, row := range m.dialogActionRows([]dialogAction{{"Add New…", ""}, {"Save", ""}, {"Cancel", "esc"}}, actionFocus, innerWidth) {
		outer.Actions = append(outer.Actions, dialogrender.Action{Text: row, Target: 100000 + i, Focused: i == actionFocus})
	}
	outerBody := dialogrender.Render(outer)
	if !e.customEdit {
		return outer, outerTargets
	}

	inner := m.dialogOptions()
	inner.Mode, inner.Title, inner.Backdrop = dialogrender.Overlay, "Custom Field", outerBody
	inner.Width, inner.ScreenWidth, inner.Height, inner.X, inner.Y = min(width-2, 58), width, height, -1, -1
	innerWidth = m.dialogInnerWidth(inner.Width)
	inner.Body = m.dialogFields([]inputFieldView{{label: "Field name", value: &e.customName, focused: e.customFocus == 0, indent: 1}}, innerWidth, false)
	inner.Body = append(inner.Body, "")
	valueStart := len(inner.Body)
	valueLabel := " Field value"
	if e.customConcealed {
		if e.customReveal {
			valueLabel += " (ctrl+r hide)"
		} else {
			valueLabel += " (ctrl+r reveal)"
		}
	}
	if e.customFocus == 1 {
		valueLabel = m.colors().accent.Render(valueLabel)
	} else {
		valueLabel = m.colors().secondary.Render(valueLabel)
	}
	inner.Body = append(inner.Body, valueLabel)
	if !strings.Contains(e.customValue.value(), "\n") {
		inner.Body = append(inner.Body, renderInputBox(inputFieldView{value: &e.customValue, secret: e.customConcealed && !e.customReveal, focused: e.customFocus == 1, indent: 1}, innerWidth, m.compactAppearance(), 0, m.colors()))
	} else {
		tmp := *e
		tmp.inputs[editNotes] = e.customValue
		if e.customConcealed && !e.customReveal {
			tmp.inputs[editNotes].text = append([]rune(nil), e.customValue.text...)
			for i, r := range tmp.inputs[editNotes].text {
				if r != '\n' {
					tmp.inputs[editNotes].text[i] = '•'
				}
			}
		}
		if e.customFocus == 1 {
			tmp.focus = editNotes
		} else {
			tmp.focus = -1
		}
		lines, cursor := tmp.renderValue(editNotes, max(1, innerWidth-1))
		capacity := max(1, min(5, height-14))
		start, end := viewportRange(len(lines), capacity, viewportOffset(cursor, len(lines), capacity, 0))
		for i := start; i < end; i++ {
			line := lines[i]
			if e.customFocus == 1 {
				line = renderEditorMultilineLine(line, i == cursor, innerWidth, m.colors())
			} else {
				line = m.colors().secondary.Render(" " + line)
			}
			inner.Body = append(inner.Body, line)
		}
	}
	mark := "[ ]"
	if e.customConcealed {
		mark = "[x]"
	}
	valueEnd := len(inner.Body)
	inner.Body = append(inner.Body, "")
	inner.Body = append(inner.Body, renderDialogAction(mark+" Concealed", "space", innerWidth, m.compactAppearance(), m.settings.ASCII, e.customFocus == 2, m.colors()))
	inner.Error = safe(e.customErr)
	for i, row := range m.dialogActionRows([]dialogAction{{"Save", ""}, {"Delete", ""}, {"Cancel", "esc"}}, e.customFocus-3, innerWidth) {
		inner.Actions = append(inner.Actions, dialogrender.Action{Text: row, Target: i + 3, Focused: e.customFocus == i+3})
	}
	targets := make([]int, len(inner.Body))
	for i := range targets {
		switch {
		case i < 2:
			targets[i] = 0
		case i < valueStart || i == valueEnd:
			targets[i] = -1
		case i < valueEnd:
			targets[i] = 1
		default:
			targets[i] = 2
		}
	}
	return inner, targets
}

func (m *Model) layoutBreadcrumb(layout viewLayout) string {
	view := m.ws.ActiveView()
	focus := 1
	if view != nil {
		focus = min(2, max(0, view.Focus))
	}
	if m.editor != nil {
		focus = 2
	}
	names := []string{"Views", "Entries", "Details"}
	location := names[focus]
	if view != nil {
		items := m.navigation()
		if view.NavIndex >= 0 && view.NavIndex < len(items) {
			location = safe(items[view.NavIndex].label) + " / " + location
		}
	}
	if focus == 2 {
		if entry := m.selected(); entry != nil {
			location = safe(entry.Get("Title")) + " / " + location
		}
	}
	back := "←"
	if m.settings.ASCII {
		back = "<"
	}
	if layout.Zoomed {
		return "  " + location + "  ·  esc restore layout"
	}
	return "  " + back + " " + location + "  ·  Tab next pane"
}

func (m *Model) visibleTabIndexes() []int {
	if m.ws == nil {
		return nil
	}
	firstBySession := make(map[string]int)
	for i, view := range m.ws.Views {
		if s := m.ws.Sessions[view.SessionID]; s != nil && s.Database() == nil {
			if _, ok := firstBySession[view.SessionID]; !ok {
				firstBySession[view.SessionID] = i
			}
		}
	}
	representative := make(map[string]int, len(firstBySession))
	for id, first := range firstBySession {
		representative[id] = first
		if session := m.ws.Sessions[id]; session != nil && session.ActiveViewID != "" {
			for i, view := range m.ws.Views {
				if view.SessionID == id && view.ID == session.ActiveViewID {
					representative[id] = i
					break
				}
			}
		}
	}
	if active := m.ws.ActiveView(); active != nil {
		if s := m.ws.Sessions[active.SessionID]; s != nil && s.Database() == nil {
			representative[active.SessionID] = m.ws.Active
		}
	}
	indexes := make([]int, 0, len(m.ws.Views))
	for i, view := range m.ws.Views {
		if s := m.ws.Sessions[view.SessionID]; s != nil && s.Database() == nil && firstBySession[view.SessionID] != i {
			continue
		}
		if s := m.ws.Sessions[view.SessionID]; s != nil && s.Database() == nil {
			indexes = append(indexes, representative[view.SessionID])
		} else {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

func (m *Model) tabLabels() []string {
	indexes := m.visibleTabIndexes()
	if len(indexes) == 0 {
		return nil
	}
	var labels []string
	compact := m.compactAppearance()
	for position, viewIndex := range indexes {
		view := m.ws.Views[viewIndex]
		s := m.ws.Sessions[view.SessionID]
		if s == nil {
			label := fmt.Sprintf("%d (unavailable)", position+1)
			if !compact {
				label = " " + label + " "
			}
			labels = append(labels, label)
			continue
		}
		label := fmt.Sprintf("%d %s", position+1, safe(filepath.Base(s.Path)))
		for _, other := range m.ws.Sessions {
			if other.ID != s.ID && filepath.Base(other.Path) == filepath.Base(s.Path) {
				label = fmt.Sprintf("%d %s (%s)", position+1, safe(filepath.Base(s.Path)), safe(filepath.Dir(s.Path)))
				break
			}
		}
		if s.Database() == nil {
			// A single vault tab represents every preserved view while locked.
		} else {
			for _, entry := range s.Database().Entries {
				if entry.UUID == view.SelectedUUID {
					if title := visibleField(entry, "Title"); title != "" {
						label = fmt.Sprintf("%d %s", position+1, title)
					}
					break
				}
			}
		}
		if !compact {
			label = " " + label + " "
		}
		labels = append(labels, label)
	}
	return labels
}

type tabSpan struct{ Index, Start, End int }

func (m *Model) tabSpans() []tabSpan {
	viewIndexes := m.visibleTabIndexes()
	labels := m.tabLabels()
	if len(labels) == 0 || m.width <= 0 {
		return nil
	}
	activeIndex := 0
	for i, viewIndex := range viewIndexes {
		if viewIndex == m.ws.Active {
			activeIndex = i
			break
		}
	}
	compact := m.compactAppearance()
	hasAddTab := m.canAddTab()
	capacity := m.width
	if hasAddTab {
		capacity = max(1, m.width-4) // Reserve a gap and the rightmost + tab.
	}
	startX := 0
	if compact && !m.settings.ASCII {
		startX = 1
		if hasAddTab {
			capacity = max(1, m.width-6)
		} else {
			capacity = max(1, m.width-2) // Keep only the outer Powerline caps.
		}
	}
	visible := map[int]string{}
	display := func(i int) string {
		label := labels[i]
		if compact && i == activeIndex {
			if m.settings.ASCII {
				return "[ " + label + " ]"
			}
			if m.smallDialogScreenOrClassic() {
				return "█ " + label + " █"
			}
			return " " + label + " "
		}
		if compact {
			return " " + label + " "
		}
		return label
	}
	visible[activeIndex] = display(activeIndex)
	used := min(capacity, lipgloss.Width(visible[activeIndex]))
	start, end := activeIndex, activeIndex+1
	for start > 0 || end < len(labels) {
		added := false
		if start > 0 {
			candidate := display(start - 1)
			need := lipgloss.Width(candidate) + 1
			if used+need <= capacity {
				start--
				visible[start] = candidate
				used += need
				added = true
			}
		}
		if end < len(labels) {
			candidate := display(end)
			need := lipgloss.Width(candidate) + 1
			if used+need <= capacity {
				visible[end] = candidate
				used += need
				end++
				added = true
			}
		}
		if !added {
			break
		}
	}
	var spans []tabSpan
	x := startX
	for i := start; i < end; i++ {
		if i != start {
			x++
		}
		width := min(startX+capacity-x, lipgloss.Width(visible[i]))
		if width <= 0 {
			break
		}
		spans = append(spans, tabSpan{Index: i, Start: x, End: x + width})
		x += width
	}
	if m.canAddTab() {
		spans = append(spans, tabSpan{Index: len(labels), Start: x + 1, End: x + 4})
	}
	return spans
}

func (m *Model) navLines(width, height int, focused bool) []string {
	styles := m.colors()
	v := m.ws.ActiveView()
	items := m.navigation()
	compact := m.compactAppearance()
	rows, start := m.sidebarViewport(height)
	counts := m.navCounts()
	componentRows := make([]listComponentRow, 0, min(height, len(rows)-start))
	for r := start; r < len(rows) && len(componentRows) < height; r++ {
		row := rows[r]
		if row.index < 0 {
			if row.label == "" {
				componentRows = append(componentRows, listComponentRow{kind: listComponentSpacer, item: -1})
			} else {
				headerIndent := "  "
				if compact {
					headerIndent = " "
				}
				label := headerIndent + strings.ToUpper(row.label) + " "
				componentRows = append(componentRows, listComponentRow{kind: listComponentHeader, item: -1, text: label, divider: row.label != "Views" || compact})
			}
			continue
		}
		i := row.index
		item := items[i]
		countValue := counts[item.key]
		itemLabel := safe(item.label)
		indent := strings.Repeat("  ", min(item.depth, 5))
		text := indent + itemLabel
		if compact {
			selectedText := text
			componentRows = append(componentRows, listComponentRow{kind: listComponentItem, item: i, text: text, selectedText: selectedText, count: fmt.Sprintf("%d", countValue), selected: i == v.NavIndex})
			continue
		}
		if row.count {
			text = "  " + indent + fmt.Sprintf("%d entries", countValue)
			componentRows = append(componentRows, listComponentRow{kind: listComponentItem, item: i, text: text, countLine: true, selected: i == v.NavIndex})
			continue
		}
		plain := styles.primary.Bold(true).Render(fit("  "+text, width))
		selectedText := styles.inactive.Bold(true).Render(fit("  "+text, width))
		if focused {
			selectedText = styles.active.Bold(true).Render(fit("  "+text, width))
		}
		componentRows = append(componentRows, listComponentRow{kind: listComponentItem, item: i, text: plain, selectedText: selectedText, selected: i == v.NavIndex})
	}
	component := m.renderListComponent(componentRows, listComponentOptions{width: width, height: height, compact: compact, ascii: m.settings.ASCII, focused: focused, sidebar: true})
	lines := make([]string, len(component))
	for i, row := range component {
		lines[i] = row.text
	}
	return lines
}

func (m *Model) entryLines(width, height int, focused bool) []string {
	styles := m.colors()
	secondary, active, inactive := styles.secondary, styles.active, styles.inactive
	compact := m.compactAppearance()
	contentWidth := max(0, width-2)
	available := contentWidth
	tw := min(available, max(7, available*40/100))
	uw := min(available-tw, max(5, available*27/100))
	urlw := max(0, available-tw-uw)
	firstColumnOnly := m.width < passwordListFullColumnsWidth
	if firstColumnOnly {
		tw, uw, urlw = available, 0, 0
	}
	cell := func(text string, width int) string {
		return fit(ansi.Truncate(text, width, "…"), width)
	}
	row := func(a, b, c string) string { return fit(cell(a, tw)+cell(b, uw)+cell(c, urlw), contentWidth) }
	heading := row("TITLE", "USERNAME", "WEBSITE")
	heading = fit(" "+heading+" ", width)
	heading = secondary.Render(heading)
	lines := []string{heading}
	entries := m.entries()
	v := m.ws.ActiveView()
	if len(entries) == 0 {
		text := "No entries in this view"
		if v.Query != "" {
			text = "No matches"
		}
		lines = append(lines, "", secondary.Render(" "+text+" "))
		if v.Query != "" {
			lines = append(lines, secondary.Render(" esc clears filter"))
		} else {
			text := " n creates an entry"
			if s := m.ws.ActiveSession(); s != nil && s.ReadOnly {
				text = " Read only · R enables writes"
			}
			lines = append(lines, secondary.Render(text))
		}
		return padLines(lines, height)
	}
	selectedIndex := -1
	for i := range entries {
		if entries[i].UUID == v.SelectedUUID {
			selectedIndex = i
			break
		}
	}
	capacity := max(1, height-1)
	start := v.EntryOffset
	if selectedIndex >= 0 {
		start = viewportOffset(selectedIndex, len(entries), capacity, v.EntryOffset)
	}
	for i := start; i < len(entries) && len(lines) < height; i++ {
		e := entries[i]
		selected := e.UUID == v.SelectedUUID
		url := strings.TrimPrefix(strings.TrimPrefix(visibleField(e, "URL"), "https://"), "http://")
		title, username := visibleField(e, "Title"), visibleField(e, "UserName")
		if showNonPasswordVaultSecurity && e.HasTOTP {
			title += " [2FA]"
		}
		if e.ExpiryEnabled && !e.Expires.IsZero() && !m.now().Before(e.Expires) {
			title += " [expired]"
		}
		if v.Query != "" && !selected {
			title = m.highlightText(title, v.Query, "Title")
			username = m.highlightText(username, v.Query, "UserName")
			url = m.highlightText(url, v.Query, "URL")
		}
		text := row(title, username, url)
		if compact {
			if selected && !m.settings.ASCII {
				text = m.listPill(text, width, focused)
			} else if selected {
				style := inactive
				if focused {
					style = active
				}
				text = style.Render(fit("["+text+"]", width))
			} else {
				text = fit(" "+text+" ", width)
			}
		} else if selected {
			text = fit(" "+text+" ", width)
			if focused {
				text = active.Render(text)
			} else {
				text = inactive.Render(text)
			}
		} else {
			text = fit(" "+text+" ", width)
		}
		lines = append(lines, text)
	}
	return padLines(lines, height)
}

func (m *Model) detailLines(width, height int, focused bool) []string {
	lines, _, scrollbar := m.detailViewportLayout(width, height)
	v := m.ws.ActiveView()
	offset := 0
	if v != nil {
		offset = min(v.DetailOffset, max(0, len(lines)-height))
	}
	visible := padLines(lines[offset:], height)
	if scrollbar {
		for i := range visible {
			visible[i] = fit(visible[i], width-1) + m.scrollbarMarker(i, height, offset, len(lines))
		}
	}
	return visible
}

func (m *Model) detailViewportLayout(width, height int) ([]string, []int, bool) {
	lines, positions := m.detailLayout(width)
	if width > 2 && height > 0 && len(lines) > height {
		lines, positions = m.detailLayout(width - 1)
		return lines, positions, true
	}
	return lines, positions, false
}

func (m *Model) scrollbarMarker(row, height, offset, total int) string {
	thumbHeight := max(1, height*height/total)
	thumbStart := (height - thumbHeight) * offset / (total - height)
	track, thumb := "│", "▐"
	if m.settings.ASCII {
		track, thumb = "|", "#"
	}
	if row >= thumbStart && row < thumbStart+thumbHeight {
		return m.colors().secondary.Render(thumb)
	}
	return m.colors().divider.Render(track)
}

func (m *Model) detailContent(width int) []string {
	lines, _ := m.detailLayout(width)
	return lines
}

type detailCacheKey struct {
	db          *vault.Database
	uuid        string
	fingerprint uint64
	focus       int
	fieldIndex  int
	compact     bool
	square      bool
	ascii       bool
	theme       string
	omarchy     themeColors
	hoverEntry  string
	hoverTag    string
	second      int64
}

type detailLayoutEntry struct {
	lines     []string
	positions []int
}

type detailLayoutCache struct {
	key     detailCacheKey
	layouts map[int]detailLayoutEntry
}

var detailFingerprintSeed = maphash.MakeSeed()

func mixDetailHash(h uint64, value string) uint64 {
	return h ^ (maphash.String(detailFingerprintSeed, value) + 0x9e3779b97f4a7c15 + (h << 6) + (h >> 2))
}

func mixDetailUint(h uint64, value uint64) uint64 {
	return h ^ (value + 0x9e3779b97f4a7c15 + (h << 6) + (h >> 2))
}

func entryDetailFingerprint(e *vault.Entry) uint64 {
	if e == nil {
		return 0
	}
	var h uint64
	for _, value := range []string{e.UUID, e.GroupUUID, e.GroupPath} {
		h = mixDetailHash(h, value)
	}
	h = mixDetailUint(h, uint64(e.Modified.UnixNano()))
	h = mixDetailUint(h, uint64(e.Expires.UnixNano()))
	h = mixDetailUint(h, uint64(e.HistoryCount))
	h = mixDetailUint(h, uint64(e.TOTPPeriodSeconds))
	flags := uint64(0)
	if e.OpaqueGroup {
		flags |= 1 << 0
	}
	if e.Recycled {
		flags |= 1 << 1
	}
	if e.ExpiryEnabled {
		flags |= 1 << 2
	}
	if e.HasTOTP {
		flags |= 1 << 3
	}
	if e.HasPassword {
		flags |= 1 << 4
	}
	if e.DetailsLoaded {
		flags |= 1 << 5
	}
	h = mixDetailUint(h, flags)
	for _, tag := range e.Tags {
		h = mixDetailHash(h, tag)
	}
	for _, name := range e.AttachmentNames {
		h = mixDetailHash(h, name)
	}
	for _, field := range e.Fields {
		h = mixDetailHash(h, field.Name)
		h = mixDetailHash(h, field.Value)
		if field.Protected {
			h = mixDetailUint(h, 1)
		}
	}
	return h
}

func (m *Model) detailLayout(width int) ([]string, []int) {
	styles := m.colors()
	secondary := styles.secondary
	row := m.selectedRow()
	if row != nil && row.OpaqueGroup {
		var lines []string
		for _, line := range dialogrender.WrapMessage("To restore this group, use Move Entry… and choose a destination. You can also permanently delete it.", max(1, width-2)) {
			lines = append(lines, secondary.Render(" "+line))
		}
		return lines, nil
	}
	e := row
	if e == nil {
		return []string{secondary.Render(" Select an entry")}, nil
	}
	if m.revealEntry != "" || len(m.revealValue) != 0 {
		return m.renderDetailLayout(e, width)
	}
	s := m.ws.ActiveSession()
	if s == nil || s.Database() == nil {
		return m.renderDetailLayout(e, width)
	}
	v := m.ws.ActiveView()
	focus, fieldIndex := 1, 0
	if v != nil {
		focus, fieldIndex = v.Focus, v.FieldIndex
	}
	key := detailCacheKey{
		db:          s.Database(),
		uuid:        e.UUID,
		fingerprint: entryDetailFingerprint(e),
		focus:       focus,
		fieldIndex:  fieldIndex,
		compact:     m.compactAppearance(),
		square:      m.smallDialogScreenOrClassic(),
		ascii:       m.settings.ASCII,
		theme:       m.settings.Theme,
		omarchy:     m.omarchyColors,
		hoverEntry:  m.hoveredTagEntry,
		hoverTag:    m.hoveredTag,
		second:      m.now().Unix(),
	}
	if m.detailCache == nil || m.detailCache.key != key {
		m.detailCache = &detailLayoutCache{key: key, layouts: make(map[int]detailLayoutEntry, 2)}
	}
	if cached, ok := m.detailCache.layouts[width]; ok {
		return cached.lines, cached.positions
	}
	lines, positions := m.renderDetailLayout(e, width)
	m.detailCache.layouts[width] = detailLayoutEntry{lines: lines, positions: positions}
	return lines, positions
}

func (m *Model) renderDetailLayout(e *vault.Entry, width int) ([]string, []int) {
	styles := m.colors()
	primary, secondary, active := styles.primary, styles.secondary, styles.active
	compact := m.compactAppearance()
	focused := false
	if v := m.ws.ActiveView(); v != nil {
		focused = v.Focus == 2
	}
	header := newItemHeader(e)
	if m.hoveredTagEntry == e.UUID {
		header.hoveredTag = m.hoveredTag
	}
	lines := header.renderWithIndent(styles, width, m.now(), focused, false, 1)
	names := fieldNamesFor(e)
	var positions []int
	for index, name := range names {
		positions = append(positions, len(lines)+2)
		label := name
		if name == "UserName" {
			label = "Username"
		} else if name == "TOTP" {
			label = "2FA Code"
		}
		label = strings.ToUpper(safe(label))
		labelLine := secondary.Render(" " + label)
		focused := false
		if v := m.ws.ActiveView(); v != nil && v.Focus == 2 && index == v.FieldIndex {
			focused = true
		}
		lines = append(lines, "", labelLine)
		value := m.fieldValue(*e, name)
		if name == "Notes" && (!e.IsProtected(name) || m.revealed(e.UUID, name)) {
			value = e.Get(name)
			if m.revealed(e.UUID, name) {
				value = string(m.revealValue)
			}
		}
		if name == "Notes" && !e.IsProtected(name) && strings.HasSuffix(e.GroupPath, "/"+runpkg.GrantGroup) {
			if grant, ok := runpkg.DecodeGrant(value); ok {
				scope := grant.Directory
				if scope == "" {
					scope = "all directories"
				}
				value = fmt.Sprintf("Entry: %s/%s\nField: %s\nExecutable: %s\nDirectory: %s\nEntry UUID: %s", grant.Group, grant.Name, grant.Field, grant.Executable, scope, grant.Entry)
				if grant.Scope == "identity" {
					value = fmt.Sprintf("Entry: %s/%s\nField: %s\nCommands: all\nDirectories: all\nEntry UUID: %s", grant.Group, grant.Name, grant.Field, grant.Entry)
				}
				if grant.Agent != "" {
					value += "\nAgent: " + grant.Agent
				}
			}
		}
		if value == "" {
			value = "—"
		}
		var valueLines []string
		for _, paragraph := range strings.Split(value, "\n") {
			wrapped := ansi.Wrap(safe(paragraph), max(1, width-2), "")
			valueLines = append(valueLines, strings.Split(wrapped, "\n")...)
		}
		multiline := strings.Contains(value, "\n")
		if focused && compact && multiline {
			for _, line := range valueLines {
				valueLine := " " + line
				lines = append(lines, active.Bold(true).Render(fit(ansi.Truncate(valueLine, width-1, "…"), width-1)))
			}
			continue
		}
		for _, line := range valueLines {
			valueLine := " " + line
			if compact {
				if focused {
					// The tight pill's edge supplies the single-cell inset.
					valueLine = line
				}
			}
			if focused {
				if compact && !m.settings.ASCII {
					lines = append(lines, renderPillTight(valueLine, width, active.Bold(true), primary, m.smallDialogScreenOrClassic()))
				} else if compact {
					lines = append(lines, active.Bold(true).Render(fit("["+ansi.Truncate(valueLine, max(0, width-2), "…")+"]", width-1)))
				} else {
					lines = append(lines, active.Bold(true).Render(fit(valueLine, width-1)))
				}
			} else {
				lines = append(lines, primary.Render(valueLine))
			}
		}
	}
	if len(e.AttachmentNames) > 0 {
		lines = append(lines, "", secondary.Render(" ATTACHMENTS"))
		for index, name := range e.AttachmentNames {
			positions = append(positions, len(lines))
			focused := false
			if v := m.ws.ActiveView(); v != nil {
				focused = v.Focus == 2 && v.FieldIndex == len(names)+index
			}
			for _, line := range strings.Split(ansi.Wrap(safe(name), max(1, width-2), ""), "\n") {
				valueLine := " " + line
				if focused && compact && !m.settings.ASCII {
					lines = append(lines, renderPillTight(line, width, active.Bold(true), primary, m.smallDialogScreenOrClassic()))
				} else if focused && compact {
					lines = append(lines, active.Bold(true).Render(fit("["+ansi.Truncate(line, max(0, width-2), "…")+"]", width-1)))
				} else if focused {
					lines = append(lines, active.Bold(true).Render(fit(valueLine, width-1)))
				} else {
					lines = append(lines, primary.Render(valueLine))
				}
			}
		}
	}
	if len(e.Tags) > 0 {
		lines = append(lines, "")
	}
	if len(e.Tags) > 0 {
		tagLine := safe("Tags: " + strings.Join(e.Tags, ", "))
		for _, line := range strings.Split(ansi.Wrap(tagLine, max(1, width-2), ""), "\n") {
			lines = append(lines, secondary.Render(" "+line))
		}
	}
	if len(e.Tags) == 0 && len(names) > 0 && names[len(names)-1] == "Notes" && strings.Contains(e.Get("Notes"), "\n") {
		lines = append(lines, "")
	}
	return lines, positions
}

func padLines(lines []string, height int) []string {
	if len(lines) > height {
		return lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines
}

func (m *Model) unlockDialogBody() ([]string, int) {
	styles := m.colors()
	accent, secondary := styles.accent, styles.secondary
	dialogWidth := min(m.width-6, 60)
	contentWidth := m.dialogInnerWidth(dialogWidth)
	path := safe(m.path)
	pathWidth := max(1, contentWidth-1)
	if cells := lipgloss.Width(path); cells > pathWidth {
		path = "…" + ansi.Cut(path, cells-pathWidth+1, cells)
	}
	body := []string{secondary.Render(" " + path)}
	body = append(body, "")
	body = append(body, m.dialogFields([]inputFieldView{{
		label: "Password", value: &m.inputs[0], secret: true,
		focused: m.inputFocus == 0, indent: 1,
	}}, contentWidth, false)...)
	if m.busy {
		body = append(body, accent.Render("Unlocking… esc cancels"))
	}
	return body, dialogWidth
}

func (m *Model) unlockOptions() dialogrender.Options {
	body, width := m.unlockDialogBody()
	opts := m.dialogOptions()
	opts.Title, opts.Body, opts.Width, opts.Error = "Unlock Vault", body, width, safe(m.err)
	rows := m.dialogActionRows([]dialogAction{{"Open", "enter"}, {"Cancel", "esc"}}, m.inputFocus-1, m.dialogInnerWidth(width))
	opts.Actions = []dialogrender.Action{{Text: rows[0], Target: 1, Focused: m.inputFocus == 1}, {Text: rows[1], Target: 2, Focused: m.inputFocus == 2}}
	return opts
}

func (m *Model) unlockLines() []string {
	opts := m.unlockOptions()
	opts.Backdrop = m.modalBackdrop()
	return dialogrender.Render(opts)
}

func (m *Model) pickerContent() []listComponentOutput {
	styles := m.colors()
	secondary := styles.secondary
	compact := m.compactAppearance()
	dialogWidth := min(m.width-6, 60)
	listWidth := m.dialogInnerWidth(dialogWidth)
	pathIndent := " "
	if compact {
		pathIndent = " "
	}
	pathText := pathIndent + m.inputs[0].display(false)
	pathLine := secondary.Render(pathText)
	if m.pickerEditing {
		pathLine = renderInputBox(inputFieldView{
			value: &m.inputs[0], focused: true, indent: 1,
		}, listWidth, compact, 0, styles)
	}
	headerIndent := " "
	rows := make([]listComponentRow, 0, m.pickerFixedRows())
	rows = append(rows, listComponentRow{kind: listComponentItem, item: -1, text: secondary.Render(" Bypass supports KeePass-compatible KDBX vaults")})
	rows = append(rows, listComponentRow{kind: listComponentSpacer, item: -1})
	recentCount := m.pickerRecentCount()
	if recentCount > 0 {
		rows = append(rows, listComponentRow{kind: listComponentHeader, item: -1, text: headerIndent + "RECENT ", divider: true})
		for i := 0; i < recentCount; i++ {
			path := m.recent[i]
			name := safe(vaultLabel(path)) + " · " + safe(filepath.Dir(path))
			if !compact {
				name = " " + name
			}
			rows = append(rows, listComponentRow{kind: listComponentItem, item: 1 + i, text: name, selected: m.pickerRecent && i == m.pickerRecentIndex, activeFill: true, pillSelected: true})
		}
	}
	rows = append(rows,
		listComponentRow{kind: listComponentHeader, item: -1, text: headerIndent + "PATH ", divider: true},
		listComponentRow{kind: listComponentItem, item: 0, text: pathLine, edgeToEdge: m.pickerEditing},
		listComponentRow{kind: listComponentSpacer, item: -1},
	)
	rows = append(rows, listComponentRow{kind: listComponentHeader, item: -1, text: headerIndent + "BROWSE ", divider: true})
	start, capacity := m.fileViewport()
	start, end := viewportRange(len(m.files), capacity, start)
	for i := start; i < end; i++ {
		f := m.files[i]
		name := safe(f.name)
		if f.dir {
			name += "/"
		}
		if !compact {
			name = " " + name
		}
		rows = append(rows, listComponentRow{kind: listComponentItem, item: 1 + recentCount + i, text: name, selected: !m.pickerEditing && !m.pickerRecent && i == m.fileIndex, activeFill: true, pillSelected: true})
	}
	if len(m.files) == 0 && capacity > 0 {
		rows = append(rows, listComponentRow{kind: listComponentItem, item: -1, text: secondary.Render("No vault files here. Enter another path.")})
	}
	browseRows := min(max(0, len(m.files)-start), capacity)
	if len(m.files) == 0 && capacity > 0 {
		browseRows = 1
	}
	for browseRows < capacity {
		rows = append(rows, listComponentRow{kind: listComponentSpacer, item: -1})
		browseRows++
	}
	component := m.renderListComponent(rows, listComponentOptions{
		width: listWidth, compact: compact, ascii: m.settings.ASCII, focused: !m.pickerEditing, sidebar: true,
	})
	return component
}

func (m *Model) pickerLines() []string {
	body, _ := listContent(m.pickerContent())
	dialogWidth := min(m.width-6, 60)
	opts := m.dialogOptions()
	opts.Mode, opts.Title, opts.Body = dialogrender.Box, "Open Vault", body
	opts.BodyRows, opts.StatusBar, opts.Error = m.pickerBodyRows(), m.pickerStatusBar(), safe(m.err)
	opts.Backdrop, opts.Width = m.modalBackdrop(), dialogWidth
	start, capacity := m.fileViewport()
	opts.Scrollbar = &dialogrender.Scrollbar{Start: m.pickerFixedRows(), Height: capacity, Offset: start, Total: len(m.files)}
	return dialogrender.Render(opts)
}

func (m *Model) helpLines() []string {
	title := "Keyboard Shortcuts"
	body, width, actionCount := m.helpBody()
	count := fmt.Sprintf("%d shortcuts", actionCount)
	compact := m.compactAppearance()
	if compact {
		count = fmt.Sprintf("%d", actionCount)
	}
	filterWidth := max(1, width-4)
	header := dialogrender.FilterHeader(title, safe(m.helpQuery.value()), m.helpQuery.cursor, "type to filter", count, filterWidth, compact, m.settings.ASCII, filterDialogStyles(m.colors()))
	capacity := m.helpCapacity(width)
	start := min(m.helpOffset, max(0, len(body)-capacity))
	end := min(len(body), start+capacity)
	return m.overlay(title, body[start:end], "", width, -1, -1, header)
}

func (m *Model) helpBody() ([]string, int, int) {
	groups, actionCount := m.helpActionGroups()
	width := min(78, m.width-4)
	if m.compactAppearance() {
		width = min(78, m.width-2)
	}
	var actions []string
	contentWidth := max(1, m.dialogInnerWidth(width)-1)
	sections := []string{"VAULTS", "VIEW", "ENTRIES", "SECRETS", "SETTINGS"}
	if strings.TrimSpace(m.helpQuery.value()) != "" || m.width < 88 {
		actions = m.helpActionColumn(groups, sections, contentWidth)
	} else {
		gap := 4
		columnWidth := max(1, (contentWidth-gap)/2)
		left := m.helpActionColumn(groups, sections[:2], columnWidth)
		right := m.helpActionColumn(groups, sections[2:], columnWidth)
		actions = make([]string, max(len(left), len(right)))
		for i := range actions {
			leftLine, rightLine := strings.Repeat(" ", columnWidth), ""
			if i < len(left) {
				leftLine = fit(left[i], columnWidth)
			}
			if i < len(right) {
				rightLine = right[i]
			}
			actions[i] = leftLine + strings.Repeat(" ", gap) + rightLine
		}
	}
	for i := range actions {
		actions[i] = " " + actions[i]
	}
	return append([]string{""}, actions...), width, actionCount
}

func (m *Model) helpCapacity(width int) int {
	opts := m.dialogOptions()
	opts.Mode, opts.Width = dialogrender.Overlay, width
	return max(1, dialogrender.ContentCapacity(opts))
}

func (m *Model) scrollHelp(delta int) {
	body, width, _ := m.helpBody()
	m.helpOffset = min(max(0, m.helpOffset+delta), max(0, len(body)-m.helpCapacity(width)))
}

func (m *Model) helpActionColumn(groups map[string][]string, sections []string, width int) []string {
	var lines []string
	for _, section := range sections {
		items := groups[section]
		if len(items) == 0 {
			continue
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.colors().secondary.Render(section))
		for _, item := range items {
			wrapped := ansi.Wrap(item, width, "  ")
			lines = append(lines, strings.Split(wrapped, "\n")...)
		}
	}
	return lines
}
