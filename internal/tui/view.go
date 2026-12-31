package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
)

func chapterKey(ch domain.Chapter) string {
	if ch.ID != "" {
		return ch.ID
	}
	return ch.URL
}

func (m *Model) View() tea.View {
	m.hitZones = m.hitZones[:0]

	var b strings.Builder

	// Header Banner
	if m.selectMode {
		b.WriteString(titleStyle.Render(" Labrador ") + " " + subtitleStyle.Render("Select Series URL for Dewey") + "\n\n")
	} else {
		prefix := titleStyle.Render(" Labrador ") + " " + subtitleStyle.Render("Webcomic Scraper & Archiver")
		b.WriteString(prefix)

		var activeCount, queuedCount int
		for _, it := range m.queue {
			switch it.Status {
			case StatusDownloading:
				activeCount++
			case StatusQueued:
				queuedCount++
			}
		}
		var badge string
		if activeCount > 0 || queuedCount > 0 {
			badge = statusDownloadingStyle.Render(fmt.Sprintf("[Queue: %d active, %d pending - press 'Q']", activeCount, queuedCount))
		} else if len(m.queue) > 0 {
			badge = statusCompletedStyle.Render(fmt.Sprintf("[Queue: %d completed - press 'Q']", len(m.queue)))
		}
		if badge != "" {
			startX := lipgloss.Width(prefix) + 2
			badgeW := lipgloss.Width(badge)
			m.addHitZone(startX, 0, startX+badgeW-1, 0, actionOpenQueue, 0)
			b.WriteString("  " + badge)
		}
		b.WriteString("\n\n")
	}

	yOffset := strings.Count(b.String(), "\n")

	// Render Screen Content
	switch m.screen {
	case screenProviders:
		b.WriteString(m.viewProviders(yOffset))
	case screenSearch:
		b.WriteString(m.viewSearch(yOffset))
	case screenBrowse:
		b.WriteString(m.viewBrowse(yOffset))
	case screenChapters:
		b.WriteString(m.viewChapters(yOffset))
	case screenQueue:
		b.WriteString(m.viewQueue(yOffset))
	}

	// Status Bar / Helper Keybindings at bottom
	b.WriteString("\n" + m.viewStatusBar())

	out := b.String()
	if m.height > 0 {
		lines := strings.Split(out, "\n")
		if len(lines) > m.height {
			out = strings.Join(lines[:m.height], "\n")
		}
	}
	v := tea.NewView(out)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m *Model) viewProviders(yOffset int) string {
	var s strings.Builder
	s.WriteString("Select provider(s) to search or browse:\n\n")

	maxVisible := len(m.providers)
	if m.height > 0 {
		maxVisible = max(4, m.height-11)
	}
	if maxVisible < 1 {
		maxVisible = 1
	}
	start := 0
	if m.providerCursor >= maxVisible {
		start = m.providerCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(m.providers) {
		end = len(m.providers)
	}

	for i := start; i < end; i++ {
		p := m.providers[i]
		cursor := " "
		if i == m.providerCursor {
			cursor = ">"
		}

		checked := "[ ]"
		if m.selectedProviders[p.ID()] {
			checked = badgeChecked
		}

		line := fmt.Sprintf("%s %s %s (%s)", cursor, checked, p.Name(), p.ID())
		var rendered string
		if i == m.providerCursor {
			rendered = selectedItemStyle.Render(line)
		} else {
			rendered = normalItemStyle.Render(line)
		}
		rowY := yOffset + strings.Count(s.String(), "\n")
		rowW := max(m.width-1, lipgloss.Width(rendered)-1)
		m.addHitZone(0, rowY, rowW, rowY, actionSelectProvider, i)
		s.WriteString(rendered + "\n")
	}

	if len(m.providers) > maxVisible {
		s.WriteString(subtitleStyle.Render(fmt.Sprintf("Showing %d-%d of %d providers", start+1, end, len(m.providers))) + "\n")
	}

	if m.selectMode {
		s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
			{label: "[ ⏎ Search ]", action: actionConfirmProviders},
			{label: "[ ␣ Toggle ]", action: actionToggleProvider},
			{label: "[ ✖ Cancel ]", action: actionQuit},
		}))
	} else {
		s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
			{label: "[ ⏎ Open ]", action: actionConfirmProviders},
			{label: "[ ␣ Toggle ]", action: actionToggleProvider},
			{label: "[ 📋 Queue ]", action: actionOpenQueue},
			{label: "[ ✖ Quit ]", action: actionQuit},
		}))
	}
	if !m.IsCompact() {
		s.WriteString(subtitleStyle.Render("Space/Tap: toggle select • Enter: open • j/k: navigate • Q: queue • q: quit"))
	}
	return s.String()
}

func (m *Model) renderTabs(yOffset int) string {
	if m.activeProvider == nil || !m.activeProvider.Capabilities().CanBrowse {
		return ""
	}

	tab1 := tabStyle.Render("1: Title Search")
	if m.activeTab == tabSearch {
		tab1 = activeTabStyle.Render("1: Title Search")
	}

	tab2 := tabStyle.Render("2: Browse Catalog")
	if m.activeTab == tabBrowse {
		tab2 = activeTabStyle.Render("2: Browse Catalog")
	}

	w1 := lipgloss.Width(tab1)
	w2 := lipgloss.Width(tab2)
	h := max(lipgloss.Height(tab1), lipgloss.Height(tab2))
	m.addHitZone(0, yOffset, w1-1, yOffset+h-1, actionTabSearch, 0)
	m.addHitZone(w1, yOffset, w1+w2-1, yOffset+h-1, actionTabBrowse, 0)

	return lipgloss.JoinHorizontal(lipgloss.Top, tab1, tab2) + "\n\n"
}

func (m *Model) renderTouchBar(startY int, buttons []touchButton) string {
	if len(buttons) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\n")
	y := startY + 1
	x := 0
	for i, btn := range buttons {
		style := touchBtnStyle
		if i == 0 {
			style = touchBtnPrimaryStyle
		}
		rendered := style.Render(btn.label)
		w := lipgloss.Width(rendered)
		if m.width > 0 && x > 0 && x+w > m.width {
			out.WriteString("\n")
			y++
			x = 0
		}
		if x > 0 {
			out.WriteString("  ")
			x += 2
		}
		m.addHitZone(x, y, x+w-1, y, btn.action, 0)
		out.WriteString(rendered)
		x += w
	}
	out.WriteString("\n")
	return out.String()
}

func (m *Model) renderSeriesDetails(item searchResultItem, width int) string {
	if width < 25 {
		return ""
	}
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(draculaPurple).Render(item.Series.Title) + "\n\n")

	b.WriteString(metadataLabelStyle.Render("Provider: ") + metadataValueStyle.Render(item.Provider.Name()) + "\n")
	if item.Series.URL != "" {
		urlStr := item.Series.URL
		if len([]rune(urlStr)) > width-12 {
			urlStr = string([]rune(urlStr)[:width-13]) + "…"
		}
		b.WriteString(metadataLabelStyle.Render("URL: ") + subtitleStyle.Render(urlStr) + "\n")
	}

	caps := item.Provider.Capabilities()
	var capList []string
	if caps.CanSearch {
		capList = append(capList, "Search")
	}
	if caps.CanBrowse {
		capList = append(capList, "Browse")
	}
	if len(capList) > 0 {
		b.WriteString(metadataLabelStyle.Render("Features: ") + metadataValueStyle.Render(strings.Join(capList, ", ")) + "\n")
	}

	b.WriteString("\n" + lipgloss.NewStyle().Bold(true).Foreground(draculaCyan).Render("Controls") + "\n")
	if m.selectMode {
		b.WriteString("• Enter / Tap: Select for Dewey\n")
		b.WriteString("• i: Search query (I: clear & type)\n")
		b.WriteString("• Esc: Exit input / Cancel\n")
	} else {
		b.WriteString("• Enter / Tap: Open chapters\n")
		b.WriteString("• j / k (↑/↓): Navigate list\n")
		b.WriteString("• g / G: Top / Bottom\n")
		b.WriteString("• ctrl+d / u: Half-page scroll\n")
		b.WriteString("• i: Search query (I: clear & type)\n")
		b.WriteString("• Esc: Exit input / Back\n")
		b.WriteString("• Q: View download queue\n")
	}

	return paneBorderStyle.Width(width).Render(b.String())
}

func (m *Model) renderChapterDetails(width int) string {
	if width < 25 {
		return ""
	}
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(draculaPurple).Render(m.activeSeries.Title) + "\n\n")

	b.WriteString(metadataLabelStyle.Render("Provider: ") + metadataValueStyle.Render(m.activeProvider.Name()) + "\n")
	b.WriteString(metadataLabelStyle.Render("Total Chapters: ") + metadataValueStyle.Render(fmt.Sprintf("%d", len(m.chapters))) + "\n")
	if len(m.downloadedChapters) > 0 {
		b.WriteString(metadataLabelStyle.Render("Saved: ") + lipgloss.NewStyle().Foreground(draculaGreen).Bold(true).Render(fmt.Sprintf("%d", len(m.downloadedChapters))) + "\n")
	}
	b.WriteString(metadataLabelStyle.Render("Selected: ") + lipgloss.NewStyle().Foreground(draculaCyan).Bold(true).Render(fmt.Sprintf("%d", len(m.selectedChapters))) + "\n")

	dest := m.seriesDir
	if dest == "" {
		if m.outputDir != "" {
			dest = filepath.Join(m.outputDir, m.activeSeries.Title)
		} else {
			libDir := downloader.ResolveDefaultLibraryDir()
			found := downloader.FindSeriesDirectoryInLibrary(libDir, m.activeSeries.Title)
			if found != "" {
				dest = found
			} else {
				dest = filepath.Join(libDir, m.activeSeries.Title)
			}
		}
	}
	if len([]rune(dest)) > width-14 {
		dest = string([]rune(dest)[:width-15]) + "…"
	}
	b.WriteString(metadataLabelStyle.Render("Destination: ") + subtitleStyle.Render(dest) + "\n")
	archive := ".cbz (Store)"
	if m.activeProvider != nil && m.activeProvider.Capabilities().Media == domain.MediaText {
		archive = ".md (Prose)"
	}
	b.WriteString(metadataLabelStyle.Render("Archive: ") + metadataValueStyle.Render(archive) + "\n")

	b.WriteString("\n" + lipgloss.NewStyle().Bold(true).Foreground(draculaCyan).Render("Controls") + "\n")
	b.WriteString("• Space / Tap: Toggle selected\n")
	b.WriteString("• a / tab: Select missing / none\n")
	b.WriteString("• d / Enter: Queue download\n")
	b.WriteString("• j / k (↑/↓): Navigate list\n")
	b.WriteString("• g / G: Top / Bottom\n")
	b.WriteString("• ctrl+d / u: Half-page scroll\n")
	b.WriteString("• Q: Open queue screen\n")
	b.WriteString("• Esc: Back to series\n")

	return paneBorderStyle.Width(width).Render(b.String())
}

func (m *Model) renderQueueDetails(visible []*QueueItem, width int) string {
	if width < 25 {
		return ""
	}
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(draculaPurple).Render("Queue Summary") + "\n\n")

	var nQueued, nDownloading, nDone, nFailed int
	for _, item := range m.queue {
		switch item.Status {
		case StatusQueued:
			nQueued++
		case StatusDownloading:
			nDownloading++
		case StatusCompleted:
			nDone++
		case StatusFailed:
			nFailed++
		}
	}

	b.WriteString(metadataLabelStyle.Render("Total Items: ") + metadataValueStyle.Render(fmt.Sprintf("%d", len(m.queue))) + "\n")
	b.WriteString(metadataLabelStyle.Render("Downloading: ") + statusDownloadingStyle.Render(fmt.Sprintf("%d", nDownloading)) + "\n")
	b.WriteString(metadataLabelStyle.Render("Queued: ") + statusQueuedStyle.Render(fmt.Sprintf("%d", nQueued)) + "\n")
	b.WriteString(metadataLabelStyle.Render("Completed: ") + statusCompletedStyle.Render(fmt.Sprintf("%d", nDone)) + "\n")
	b.WriteString(metadataLabelStyle.Render("Failed: ") + statusFailedStyle.Render(fmt.Sprintf("%d", nFailed)) + "\n\n")

	if len(visible) > 0 && m.queueCursor < len(visible) {
		selected := visible[m.queueCursor]
		b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(draculaPink).Render("Selected Item") + "\n")
		b.WriteString(metadataLabelStyle.Render("Series: ") + metadataValueStyle.Render(selected.Series.Title) + "\n")
		b.WriteString(metadataLabelStyle.Render("Chapter: ") + metadataValueStyle.Render(selected.Chapter.Title) + "\n")
		if selected.ErrorMessage != "" {
			b.WriteString(statusFailedStyle.Render("Error: "+selected.ErrorMessage) + "\n")
		}
	}

	b.WriteString("\n" + lipgloss.NewStyle().Bold(true).Foreground(draculaCyan).Render("Controls") + "\n")
	b.WriteString("• r: Resume failed downloads\n")
	b.WriteString("• f: Toggle hide completed\n")
	b.WriteString("• c: Clear completed\n")
	b.WriteString("• j/k: Navigate • Esc/Q: Back\n")

	return paneBorderStyle.Width(width).Render(b.String())
}

func (m *Model) viewSearch(yOffset int) string {
	var s strings.Builder

	if !m.selectMode {
		s.WriteString(m.renderTabs(yOffset))
	}

	var modeTag string
	var modeHelp string
	if m.textInput.Focused() {
		modeTag = lipgloss.NewStyle().Bold(true).Foreground(draculaPink).Render("[INSERT]")
		modeHelp = subtitleStyle.Render(" (Esc: normal mode • Enter: search)")
	} else {
		modeTag = lipgloss.NewStyle().Bold(true).Foreground(draculaGreen).Render("[NORMAL]")
		modeHelp = subtitleStyle.Render(" (i: type query • I: clear & type • Esc: back)")
	}

	searchLineY := yOffset + strings.Count(s.String(), "\n")
	searchLine := "Search " + modeTag + ": " + m.textInput.View() + modeHelp
	searchW := max(m.width-1, lipgloss.Width(searchLine)-1)
	m.addHitZone(0, searchLineY, searchW, searchLineY, actionFocusSearch, 0)
	s.WriteString(searchLine + "\n\n")

	renderSearchTouchBar := func() {
		if m.selectMode {
			s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
				{label: "[ ⏎ Select ]", action: actionOpenSeries},
				{label: "[ 🔍 Search ]", action: actionFocusSearch},
				{label: "[ ✖ Back ]", action: actionBack},
			}))
		} else {
			s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
				{label: "[ ⏎ Open ]", action: actionOpenSeries},
				{label: "[ 🔍 Search ]", action: actionFocusSearch},
				{label: "[ 📋 Queue ]", action: actionOpenQueue},
				{label: "[ ✖ Back ]", action: actionBack},
			}))
		}
	}

	if m.isLoading {
		s.WriteString(m.spinner.View() + " Searching...\n")
		renderSearchTouchBar()
		return s.String()
	}

	if len(m.searchResults) == 0 {
		if m.textInput.Focused() {
			s.WriteString(subtitleStyle.Render("Type title above and press Enter to search.") + "\n")
		} else {
			s.WriteString(subtitleStyle.Render("Press 'i' or tap Search to type a query. Press Esc or Back to return.") + "\n")
		}
		renderSearchTouchBar()
		return s.String()
	}

	// Window viewport around cursor to prevent vertical overflow
	maxVisible := 14
	if m.height > 10 {
		maxVisible = max(4, m.height-13)
	}
	start := 0
	if m.searchCursor >= maxVisible {
		start = m.searchCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(m.searchResults) {
		end = len(m.searchResults)
	}

	isDesktop := !m.IsCompact()
	listWidth := m.width - 4
	if isDesktop {
		listWidth = (m.width * 54) / 100
	}
	if listWidth < 20 {
		listWidth = 76
	}

	listStartY := yOffset + strings.Count(s.String(), "\n")
	var listBuilder strings.Builder
	for i := start; i < end; i++ {
		item := m.searchResults[i]
		cursor := " "
		if i == m.searchCursor {
			cursor = ">"
		}

		line := fmt.Sprintf("%s [%s] %s", cursor, item.Provider.Name(), item.Series.Title)
		runes := []rune(line)
		if len(runes) > listWidth && listWidth > 1 {
			line = string(runes[:listWidth-1]) + "…"
		}

		var rendered string
		if i == m.searchCursor {
			rendered = selectedItemStyle.Render(line)
		} else {
			rendered = normalItemStyle.Render(line)
		}
		rowY := listStartY + strings.Count(listBuilder.String(), "\n")
		rowW := max(listWidth-1, lipgloss.Width(rendered)-1)
		if !isDesktop {
			rowW = max(m.width-1, rowW)
		}
		m.addHitZone(0, rowY, rowW, rowY, actionSelectSeries, i)
		listBuilder.WriteString(rendered + "\n")
	}

	if len(m.searchResults) > maxVisible {
		listBuilder.WriteString(subtitleStyle.Render(fmt.Sprintf("Showing %d-%d of %d series", start+1, end, len(m.searchResults))))
		listBuilder.WriteByte('\n')
	}

	if isDesktop {
		rightWidth := m.width - listWidth - 5
		var rightPane string
		if m.searchCursor < len(m.searchResults) {
			rightPane = m.renderSeriesDetails(m.searchResults[m.searchCursor], rightWidth)
		}
		s.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, listBuilder.String(), "  ", rightPane) + "\n")
		renderSearchTouchBar()
		s.WriteString(subtitleStyle.Render("j/k: navigate • Enter: open • i: search • I: clear • Esc: back • Q: queue"))
	} else {
		s.WriteString(listBuilder.String())
		renderSearchTouchBar()
	}
	return s.String()
}

func (m *Model) viewBrowse(yOffset int) string {
	var s strings.Builder
	s.WriteString(m.renderTabs(yOffset))

	sortLabel := fmt.Sprintf("Sort: %s (s)", m.browseSort)
	tagLabel := "Tag: all (t)"
	if m.activeTag != nil {
		tagLabel = fmt.Sprintf("Tag: %s (t, a to clear)", m.activeTag.Label)
	}
	sep := " • "
	headerY := yOffset + strings.Count(s.String(), "\n")
	sortW := lipgloss.Width(sortLabel)
	sepW := lipgloss.Width(sep)
	tagW := lipgloss.Width(tagLabel)
	m.addHitZone(0, headerY, sortW-1, headerY, actionCycleSort, 0)
	if m.activeProvider != nil && m.activeProvider.Capabilities().HasTags {
		m.addHitZone(sortW+sepW, headerY, sortW+sepW+tagW-1, headerY, actionOpenTags, 0)
	}
	s.WriteString(subtitleStyle.Render(sortLabel+sep+tagLabel) + "\n\n")

	if m.tagPickerOpen {
		s.WriteString(m.renderTagPicker(yOffset + strings.Count(s.String(), "\n")))
		return s.String()
	}

	renderBrowseTouchBar := func() {
		buttons := []touchButton{
			{label: "[ ⏎ Open ]", action: actionOpenSeries},
			{label: "[ ⇅ Sort ]", action: actionCycleSort},
		}
		if m.activeProvider != nil && m.activeProvider.Capabilities().HasTags {
			buttons = append(buttons, touchButton{label: "[ 🏷 Tags ]", action: actionOpenTags})
		}
		if m.activeTag != nil {
			buttons = append(buttons, touchButton{label: "[ ✕ Clear Tag ]", action: actionClearTag})
		}
		buttons = append(buttons,
			touchButton{label: "[ 📋 Queue ]", action: actionOpenQueue},
			touchButton{label: "[ ✖ Back ]", action: actionBack},
		)
		s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), buttons))
	}

	if m.isLoading {
		s.WriteString(m.spinner.View() + " Loading catalog...\n")
		renderBrowseTouchBar()
		return s.String()
	}

	if len(m.searchResults) == 0 {
		s.WriteString(subtitleStyle.Render("No series found.") + "\n")
		renderBrowseTouchBar()
		return s.String()
	}

	maxVisible := 14
	if m.height > 12 {
		maxVisible = max(4, m.height-14)
	}
	start := 0
	if m.searchCursor >= maxVisible {
		start = m.searchCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(m.searchResults) {
		end = len(m.searchResults)
	}

	for i := start; i < end; i++ {
		item := m.searchResults[i]
		cursor := " "
		if i == m.searchCursor {
			cursor = ">"
		}

		line := fmt.Sprintf("%s %s", cursor, item.Series.Title)
		var rendered string
		if i == m.searchCursor {
			rendered = selectedItemStyle.Render(line)
		} else {
			rendered = normalItemStyle.Render(line)
		}
		rowY := yOffset + strings.Count(s.String(), "\n")
		rowW := max(m.width-1, lipgloss.Width(rendered)-1)
		m.addHitZone(0, rowY, rowW, rowY, actionSelectSeries, i)
		s.WriteString(rendered + "\n")
	}

	if len(m.searchResults) > maxVisible {
		s.WriteString(subtitleStyle.Render(fmt.Sprintf("Showing %d-%d of %d series", start+1, end, len(m.searchResults))) + "\n")
	}

	renderBrowseTouchBar()
	if !m.IsCompact() {
		s.WriteString(subtitleStyle.Render("Tab: Title search • s: Cycle sort • t: Tags • Enter: Open • Q: Queue • Esc: Back"))
	}
	return s.String()
}

// renderTagPicker draws the genre overlay shown instead of the browse results.
func (m *Model) renderTagPicker(yOffset int) string {
	var s strings.Builder
	s.WriteString(subtitleStyle.Render("Select a tag (j/k: move • ⏎/Tap: filter • a: all • Esc: cancel)") + "\n\n")

	renderTagTouchBar := func() {
		s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
			{label: "[ ⏎ Apply ]", action: actionApplyTag},
			{label: "[ ★ All Tags ]", action: actionClearTag},
			{label: "[ ✖ Cancel ]", action: actionCloseTags},
		}))
	}

	if len(m.tags) == 0 {
		s.WriteString(subtitleStyle.Render("No tags available.") + "\n")
		renderTagTouchBar()
		return s.String()
	}

	maxVisible := 14
	if m.height > 12 {
		maxVisible = max(4, m.height-16)
	}
	start := 0
	if m.tagCursor >= maxVisible {
		start = m.tagCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(m.tags) {
		end = len(m.tags)
	}

	for i := start; i < end; i++ {
		cursor := " "
		if i == m.tagCursor {
			cursor = ">"
		}

		label := m.tags[i].Label
		if m.activeTag != nil && m.activeTag.ID == m.tags[i].ID {
			label += " ✓"
		}

		line := fmt.Sprintf("%s %s", cursor, label)
		var rendered string
		if i == m.tagCursor {
			rendered = selectedItemStyle.Render(line)
		} else {
			rendered = normalItemStyle.Render(line)
		}
		rowY := yOffset + strings.Count(s.String(), "\n")
		rowW := max(m.width-1, lipgloss.Width(rendered)-1)
		m.addHitZone(0, rowY, rowW, rowY, actionSelectTag, i)
		s.WriteString(rendered + "\n")
	}

	if len(m.tags) > maxVisible {
		s.WriteString(subtitleStyle.Render(fmt.Sprintf("Showing %d-%d of %d tags", start+1, end, len(m.tags))) + "\n")
	}
	renderTagTouchBar()
	return s.String()
}

func (m *Model) viewChapters(yOffset int) string {
	var s strings.Builder
	fmt.Fprintf(&s, "Series: %s\n\n", m.activeSeries.Title)

	renderChapterTouchBar := func() {
		s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
			{label: "[ ␣ Toggle ]", action: actionToggleChapter},
			{label: "[ ✓ Missing ]", action: actionToggleMissingChaps},
			{label: "[ 📥 Download ]", action: actionDownloadChapters},
			{label: "[ 📋 Queue ]", action: actionOpenQueue},
			{label: "[ ✖ Back ]", action: actionBack},
		}))
	}

	if m.isLoading {
		s.WriteString(m.spinner.View() + " Loading chapters...\n")
		renderChapterTouchBar()
		return s.String()
	}

	if len(m.chapters) == 0 {
		s.WriteString(subtitleStyle.Render("No chapters found for this series.") + "\n")
		renderChapterTouchBar()
		return s.String()
	}

	// Window viewport around cursor
	maxVisible := 16
	if m.height > 10 {
		maxVisible = max(4, m.height-12)
	}
	start := 0
	if m.chapterCursor >= maxVisible {
		start = m.chapterCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(m.chapters) {
		end = len(m.chapters)
	}

	isDesktop := !m.IsCompact()
	listWidth := m.width - 4
	if isDesktop {
		listWidth = (m.width * 54) / 100
	}
	if listWidth < 20 {
		listWidth = 76
	}

	listStartY := yOffset + strings.Count(s.String(), "\n")
	var listBuilder strings.Builder
	for i := start; i < end; i++ {
		ch := m.chapters[i]
		cursor := " "
		if i == m.chapterCursor {
			cursor = ">"
		}

		key := chapterKey(ch)
		checked := "[ ]"
		if m.selectedChapters[key] {
			checked = badgeChecked
		}

		savedBadge := ""
		badgeCols := 0
		if m.downloadedChapters[key] != "" {
			savedBadge = " " + badgeSaved
			badgeCols = 10 // " [✓ Saved]" occupies 10 display columns
		}

		prefix := fmt.Sprintf("%s %s ", cursor, checked)
		prefixCols := 6

		maxTitleCols := listWidth - prefixCols - badgeCols
		if maxTitleCols < 10 {
			maxTitleCols = 10
		}

		chTitle := ch.Title
		titleRunes := []rune(chTitle)
		if len(titleRunes) > maxTitleCols {
			chTitle = string(titleRunes[:maxTitleCols-1]) + "…"
		}

		line := fmt.Sprintf("%s%s%s", prefix, chTitle, savedBadge)
		var rendered string
		if i == m.chapterCursor {
			rendered = selectedItemStyle.Render(line)
		} else {
			rendered = normalItemStyle.Render(line)
		}
		rowY := listStartY + strings.Count(listBuilder.String(), "\n")
		rowW := max(listWidth-1, lipgloss.Width(rendered)-1)
		if !isDesktop {
			rowW = max(m.width-1, rowW)
		}
		m.addHitZone(0, rowY, rowW, rowY, actionSelectChapter, i)
		listBuilder.WriteString(rendered + "\n")
	}

	if len(m.chapters) > maxVisible {
		listBuilder.WriteByte('\n')
		listBuilder.WriteString(subtitleStyle.Render(fmt.Sprintf("Showing %d-%d of %d chapters", start+1, end, len(m.chapters))))
		listBuilder.WriteByte('\n')
	}

	if isDesktop {
		rightWidth := m.width - listWidth - 5
		rightPane := m.renderChapterDetails(rightWidth)
		s.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, listBuilder.String(), "  ", rightPane) + "\n")
		renderChapterTouchBar()
		s.WriteString(subtitleStyle.Render("Space/Tap: toggle • a: select missing/none • d/Enter: download • j/k: navigate • Q: queue • Esc: back"))
	} else {
		s.WriteString(listBuilder.String())
		renderChapterTouchBar()
	}
	return s.String()
}

func (m *Model) viewQueue(yOffset int) string {
	var s strings.Builder

	filterLabel := "Showing All"
	if m.hideCompleted {
		filterLabel = "Hiding Completed"
	}

	fmt.Fprintf(&s, "Download Queue [%s] (press 'f' to toggle filter)\n\n", filterLabel)

	renderQueueTouchBar := func() {
		s.WriteString(m.renderTouchBar(yOffset+strings.Count(s.String(), "\n"), []touchButton{
			{label: "[ 🔄 Resume ]", action: actionResumeQueue},
			{label: "[ ✕ Cancel ]", action: actionCancelQueueItem},
			{label: "[ 👁 Filter ]", action: actionToggleQueueFilter},
			{label: "[ 🧹 Clear ]", action: actionClearCompletedQueue},
			{label: "[ ✖ Back ]", action: actionBack},
		}))
	}

	// 1. Unified Progress Bar (similar to mangal)
	var nQueued, nDownloading, nDone, nFailed int
	for _, item := range m.queue {
		switch item.Status {
		case StatusQueued:
			nQueued++
		case StatusDownloading:
			nDownloading++
		case StatusCompleted:
			nDone++
		case StatusFailed:
			nFailed++
		}
	}

	total := len(m.queue)
	if total > 0 {
		finished := nDone + nFailed
		pct := int(float64(finished) / float64(total) * 100)

		counts := fmt.Sprintf("%3d queued · %3d downloading · %3d done · %3d failed (%d%%)", nQueued, nDownloading, nDone, nFailed, pct)
		s.WriteString(counts + "\n")

		barWidth := len([]rune(counts))
		if barWidth < 35 {
			barWidth = 35
		}
		if barWidth > 60 {
			barWidth = 60
		}

		fill := int(float64(finished) / float64(total) * float64(barWidth))
		if fill > barWidth {
			fill = barWidth
		}

		filledPart := lipgloss.NewStyle().Foreground(draculaGreen).Render(strings.Repeat("▰", fill))
		emptyPart := lipgloss.NewStyle().Foreground(draculaComment).Render(strings.Repeat("▱", barWidth-fill))
		s.WriteString(filledPart + emptyPart + "\n\n")
	}

	visible := m.filteredQueue()
	if len(visible) == 0 {
		if len(m.queue) == 0 {
			s.WriteString(subtitleStyle.Render("Download queue is empty. Select chapters with 'd' to queue them.") + "\n")
		} else {
			s.WriteString(subtitleStyle.Render("All downloads completed! (press 'f' or tap Filter to show completed)") + "\n")
		}
		renderQueueTouchBar()
		if !m.IsCompact() {
			s.WriteString(subtitleStyle.Render("esc / Q: back to previous screen"))
		}
		return s.String()
	}

	// Window queue viewport to visible lines
	maxVisible := 14
	if m.height > 12 {
		maxVisible = max(4, m.height-14)
	}
	start := 0
	if m.queueCursor >= maxVisible {
		start = m.queueCursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(visible) {
		end = len(visible)
		start = end - maxVisible
		if start < 0 {
			start = 0
		}
	}
	windowed := visible[start:end]

	// 2. Group chapters by series for windowed subset
	type seriesGroup struct {
		seriesKey string
		series    domain.Series
		provider  provider.Provider
		items     []struct {
			indexInVisible int
			item           *QueueItem
		}
	}

	var groups []seriesGroup
	groupMap := make(map[string]int)

	for relIdx, item := range windowed {
		absIdx := start + relIdx
		key := fmt.Sprintf("%s:%s", item.Provider.ID(), item.Series.ID)
		gIdx, exists := groupMap[key]
		if !exists {
			gIdx = len(groups)
			groupMap[key] = gIdx
			groups = append(groups, seriesGroup{
				seriesKey: key,
				series:    item.Series,
				provider:  item.Provider,
			})
		}
		groups[gIdx].items = append(groups[gIdx].items, struct {
			indexInVisible int
			item           *QueueItem
		}{
			indexInVisible: absIdx,
			item:           item,
		})
	}

	isDesktop := !m.IsCompact()
	listWidth := m.width - 4
	if isDesktop {
		listWidth = (m.width * 56) / 100
	}
	if listWidth < 20 {
		listWidth = 76
	}

	listStartY := yOffset + strings.Count(s.String(), "\n")
	var listBuilder strings.Builder
	for _, g := range groups {
		header := fmt.Sprintf("📚 %s (%s)", g.series.Title, g.provider.Name())
		listBuilder.WriteString(seriesHeaderStyle.Render(header) + "\n")

		for _, entry := range g.items {
			cursor := "  "
			if entry.indexInVisible == m.queueCursor {
				cursor = "> "
			}

			var statusStr string
			switch entry.item.Status {
			case StatusDownloading:
				statusStr = statusDownloadingStyle.Render(fmt.Sprintf("[%s DOWNLOADING]", m.spinner.View()))
			case StatusCompleted:
				statusStr = badgeDone
			case StatusFailed:
				statusStr = badgeFailed
			default:
				statusStr = badgeQueued
			}

			line := fmt.Sprintf("%s%s %s", cursor, statusStr, entry.item.Chapter.Title)
			if entry.item.ErrorMessage != "" {
				line += fmt.Sprintf(" - %s", statusFailedStyle.Render(entry.item.ErrorMessage))
			}
			runes := []rune(line)
			if len(runes) > listWidth && listWidth > 1 {
				line = string(runes[:listWidth-1]) + "…"
			}

			var rendered string
			if entry.indexInVisible == m.queueCursor {
				rendered = selectedItemStyle.Render(line)
			} else {
				rendered = normalItemStyle.Render(line)
			}
			rowY := listStartY + strings.Count(listBuilder.String(), "\n")
			rowW := max(listWidth-1, lipgloss.Width(rendered)-1)
			if !isDesktop {
				rowW = max(m.width-1, rowW)
			}
			m.addHitZone(0, rowY, rowW, rowY, actionSelectQueueItem, entry.indexInVisible)
			listBuilder.WriteString(rendered + "\n")
		}
	}

	if len(visible) > maxVisible {
		listBuilder.WriteByte('\n')
		listBuilder.WriteString(subtitleStyle.Render(fmt.Sprintf("Showing %d-%d of %d items (%d total in queue)", start+1, end, len(visible), len(m.queue))))
		listBuilder.WriteByte('\n')
	}

	if isDesktop {
		rightWidth := m.width - listWidth - 5
		rightPane := m.renderQueueDetails(visible, rightWidth)
		s.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, listBuilder.String(), "  ", rightPane) + "\n")
		renderQueueTouchBar()
		s.WriteString(subtitleStyle.Render("j/k: navigate • x: cancel chapter • X: cancel series • r: resume • f: filter • c: clear • Esc/Q: back"))
	} else {
		s.WriteString(listBuilder.String())
		renderQueueTouchBar()
	}
	return s.String()
}

func (m *Model) viewStatusBar() string {
	status := m.statusMsg
	if status == "" {
		status = "Ready"
	}
	return statusBarStyle.Render(status)
}
