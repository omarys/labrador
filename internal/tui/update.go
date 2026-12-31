package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
)

func (m *Model) filteredQueue() []*QueueItem {
	if !m.hideCompleted {
		return m.queue
	}
	out := make([]*QueueItem, 0, len(m.queue))
	for _, item := range m.queue {
		if item.Status != StatusCompleted {
			out = append(out, item)
		}
	}
	return out
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.MouseMsg:
		return m.handleMouse(msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

	case spinner.TickMsg:
		if m.isLoading || m.isDownloading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			cmds = append(cmds, cmd)
		}

	case providerSearchChunkMsg:
		if m.pendingSearches > 0 {
			m.pendingSearches--
		}
		if m.pendingSearches == 0 {
			m.isLoading = false
		}

		if msg.err == nil && len(msg.results) > 0 {
			for _, s := range msg.results {
				m.searchResults = append(m.searchResults, searchResultItem{
					Provider: msg.provider,
					Series:   s,
				})
			}
			if m.pendingSearches > 0 {
				m.statusMsg = fmt.Sprintf("Found %d results (%d searching...)", len(m.searchResults), m.pendingSearches)
			} else {
				m.statusMsg = fmt.Sprintf("Found %d results", len(m.searchResults))
			}
		} else if len(m.searchResults) == 0 && m.pendingSearches == 0 {
			m.statusMsg = "No series found."
		}

		if m.selectMode {
			m.textInput.Blur()
		}

	case searchResultMsg:
		m.isLoading = false
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error: %v", msg.err)
		} else {
			m.searchResults = msg.results
			m.searchCursor = 0
			m.statusMsg = fmt.Sprintf("Found %d results", len(msg.results))
		}
		if m.selectMode {
			m.textInput.Blur()
		}

	case tagsResultMsg:
		if msg.err != nil {
			m.tagPickerOpen = false
			m.statusMsg = "Tags unavailable: " + msg.err.Error()
			return m, nil
		}
		if m.tagsCache == nil {
			m.tagsCache = make(map[string][]domain.Tag)
		}
		m.tagsCache[msg.providerID] = msg.tags
		if m.activeProvider != nil && m.activeProvider.ID() == msg.providerID {
			m.tags = msg.tags
			m.tagCursor = 0
			m.tagPickerOpen = true
		}

	case chaptersResultMsg:
		m.isLoading = false
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Error: %v", msg.err)
		} else {
			m.chapters = msg.chapters
			m.chapterCursor = 0
			m.selectedChapters = make(map[string]bool)
			m.downloadedChapters = make(map[string]string)
			m.statusMsg = fmt.Sprintf("Found %d chapters", len(msg.chapters))
			if msg.cacheKey != "" {
				m.chapterCache[msg.cacheKey] = msg.chapters
			}

			// Scan target directory for existing chapter files of the active media type
			media := domain.MediaImage
			if m.activeProvider != nil {
				media = m.activeProvider.Capabilities().Media
			}
			targetDir := m.seriesDir
			if targetDir == "" && m.outputDir != "" {
				targetDir = filepath.Join(m.outputDir, m.activeSeries.Title)
			}
			if targetDir == "" {
				libDir := downloader.ResolveDefaultLibraryDir()
				found := downloader.FindSeriesDirectoryInLibrary(libDir, m.activeSeries.Title)
				if found != "" {
					targetDir = found
				} else {
					targetDir = filepath.Join(libDir, m.activeSeries.Title)
				}
			}
			if targetDir != "" {
				for _, ch := range m.chapters {
					if existing := downloader.FindExistingChapterFile(targetDir, m.activeSeries, ch, media); existing != "" {
						m.downloadedChapters[chapterKey(ch)] = existing
					}
				}
				if len(m.downloadedChapters) > 0 {
					m.statusMsg = fmt.Sprintf("Found %d chapters (%d already saved)", len(msg.chapters), len(m.downloadedChapters))
				}
			}
		}

	case queueDownloadFinishedMsg:
		found := false
		for _, item := range m.queue {
			if item.ID == msg.itemID {
				found = true
				item.cancelFunc = nil
				if msg.err != nil {
					item.Status = StatusFailed
					item.ErrorMessage = msg.err.Error()
					m.statusMsg = fmt.Sprintf("Download failed: %s (%v)", item.Chapter.Title, msg.err)
				} else if msg.skipped {
					item.Status = StatusCompleted
					m.statusMsg = fmt.Sprintf("Already saved: %s (%s)", item.Chapter.Title, item.Series.Title)
				} else {
					item.Status = StatusCompleted
					m.statusMsg = fmt.Sprintf("Downloaded: %s (%s)", item.Chapter.Title, item.Series.Title)
				}
				break
			}
		}
		if found && msg.err == nil {
			if m.completedQueueIDs == nil {
				m.completedQueueIDs = make(map[string]bool)
			}
			m.completedQueueIDs[msg.itemID] = true
		}
		if found && msg.err == nil && msg.series.ID == m.activeSeries.ID && msg.path != "" {
			if m.downloadedChapters == nil {
				m.downloadedChapters = make(map[string]string)
			}
			m.downloadedChapters[chapterKey(msg.chapter)] = msg.path
		}
		m.SyncPersistedQueue()
		nextModel, nextCmd := m.startNextDownload()
		return nextModel, tea.Batch(dumpQueueAsyncCmd(m.queue, m.completedQueueIDs), nextCmd)

	case startQueueProcessingMsg:
		return m.startNextDownload()

	case queueSyncTickMsg:
		var tickCmds []tea.Cmd
		if !m.selectMode && QueueSyncInterval > 0 {
			tickCmds = append(tickCmds, queueSyncTickCmd())
		}
		if added := m.SyncPersistedQueue(); added > 0 {
			wasDownloading := m.isDownloading
			m.statusMsg = fmt.Sprintf("Picked up %d queued download(s) from another session", added)
			nextModel, nextCmd := m.startNextDownload()
			if nextCmd != nil {
				tickCmds = append(tickCmds, nextCmd)
			}
			if !wasDownloading && m.isDownloading {
				tickCmds = append(tickCmds, m.spinner.Tick)
			}
			return nextModel, tea.Batch(tickCmds...)
		}
		return m, tea.Batch(tickCmds...)

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			if m.cancelFunc != nil {
				m.cancelFunc()
			}
			_ = m.DumpQueue()
			return m, tea.Quit

		case "Q":
			if !m.textInput.Focused() {
				// Toggle into/out of Download Queue screen
				if m.screen != screenQueue {
					m.openQueueScreen()
				} else {
					m.screen = m.previousScreen
				}
				return m, nil
			}

		case "q":
			if !m.textInput.Focused() {
				if m.selectMode {
					return m, tea.Quit
				}
				if m.screen == screenProviders {
					return m.quitApp()
				}
				if m.screen == screenQueue {
					m.screen = m.previousScreen
					return m, nil
				}
				// Go back one screen
				return m.handleBack()
			}

		case "esc":
			if m.tagPickerOpen {
				// The genre overlay swallows Esc instead of navigating back a screen.
				m.tagPickerOpen = false
				return m, nil
			}
			if m.textInput.Focused() {
				m.textInput.Blur()
			} else if m.selectMode {
				// Select mode starts on the provider screen, so the only way back is
				// out: step back through the search screen first, then quit.
				if m.screen == screenProviders {
					return m, tea.Quit
				}
				return m.handleBack()
			} else if m.screen == screenQueue {
				m.screen = m.previousScreen
				return m, nil
			} else {
				return m.handleBack()
			}

		default:
			switch m.screen {
			case screenProviders:
				return m.updateProviders(msg)
			case screenSearch, screenBrowse:
				return m.updateSearchBrowse(msg)
			case screenChapters:
				return m.updateChapters(msg)
			case screenQueue:
				return m.updateQueue(msg)
			}
		}
	}

	if m.textInput.Focused() {
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(msg)
		cmds = append(cmds, cmd)
	}

	return m, tea.Batch(cmds...)
}

func (m *Model) handleBack() (tea.Model, tea.Cmd) {
	switch m.screen {
	case screenChapters:
		if m.directChaptersMode {
			return m, tea.Quit
		}
		if m.activeTab == tabBrowse {
			m.screen = screenBrowse
		} else {
			m.screen = screenSearch
		}
	case screenSearch, screenBrowse:
		m.screen = screenProviders
		m.searchResults = nil
	case screenQueue:
		m.screen = m.previousScreen
	}
	return m, nil
}

func (m *Model) updateProviders(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "J", "down", "ctrl+n":
		if m.providerCursor < len(m.providers)-1 {
			m.providerCursor++
		}
	case "k", "K", "up", "ctrl+p":
		if m.providerCursor > 0 {
			m.providerCursor--
		}
	case "space", " ":
		// Toggle multi-selection
		m.toggleProviderAt(m.providerCursor)
	case "enter":
		return m.confirmProviders()
	}
	return m, nil
}

func (m *Model) toggleProviderAt(idx int) {
	if idx < 0 || idx >= len(m.providers) {
		return
	}
	p := m.providers[idx]
	m.selectedProviders[p.ID()] = !m.selectedProviders[p.ID()]
}

func (m *Model) confirmProviders() (tea.Model, tea.Cmd) {
	if len(m.providers) == 0 {
		return m, nil
	}

	// Count selected
	var selected []provider.Provider
	for _, p := range m.providers {
		if m.selectedProviders[p.ID()] {
			selected = append(selected, p)
		}
	}

	if len(selected) > 1 {
		// Multi-provider: go directly to unified search
		m.activeProvider = nil
	} else if len(selected) == 1 {
		// Single provider: open tabbed view for the one the user checked
		m.activeProvider = selected[0]
	} else {
		// Nothing checked: fall back to the provider under the cursor
		m.activeProvider = m.providers[m.providerCursor]
	}

	m.screen = screenSearch
	if m.activeProvider != nil {
		m.activeTab = tabSearch
	}
	m.textInput.Blur()

	// Select mode arrives with a pre-filled query (`select --query`), so the
	// user only picks providers here and the search starts immediately.
	if m.selectMode {
		if q := strings.TrimSpace(m.textInput.Value()); q != "" {
			m.isLoading = true
			return m, m.performSearchCmd(q)
		}
	}
	return m, nil
}

func (m *Model) updateSearchBrowse(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// If search input is focused (INSERT MODE):
	if m.textInput.Focused() {
		switch msg.String() {
		case "esc":
			m.textInput.Blur()
			return m, nil
		case "enter":
			query := strings.TrimSpace(m.textInput.Value())
			m.textInput.Blur()
			if query != "" {
				m.isLoading = true
				return m, m.performSearchCmd(query)
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(msg)
		return m, cmd
	}

	// TAG PICKER MODE: navigation is captured while the genre overlay is visible
	// (Esc is handled by the global key handler above).
	if m.tagPickerOpen {
		switch msg.String() {
		case "j", "down", "ctrl+n":
			if m.tagCursor < len(m.tags)-1 {
				m.tagCursor++
			}
		case "k", "up", "ctrl+p":
			if m.tagCursor > 0 {
				m.tagCursor--
			}
		case "enter":
			return m.applyTagAt(m.tagCursor)
		case "a":
			return m.clearActiveTag()
		}
		return m, nil
	}

	// NORMAL NAVIGATION MODE:
	switch msg.String() {
	case "i":
		m.activeTab = tabSearch
		m.screen = screenSearch
		m.textInput.Focus()
		return m, textinput.Blink

	case "I":
		m.activeTab = tabSearch
		m.screen = screenSearch
		m.textInput.SetValue("")
		m.textInput.Focus()
		return m, textinput.Blink

	case "/":
		m.activeTab = tabSearch
		m.screen = screenSearch
		m.textInput.Focus()
		return m, textinput.Blink

	case "tab":
		if m.activeProvider != nil && m.activeProvider.Capabilities().CanBrowse {
			if m.activeTab == tabSearch {
				return m.switchToBrowseTab()
			}
			return m.switchToSearchTab()
		}

	case "h", "left", "1":
		if m.activeProvider != nil && m.activeTab == tabBrowse {
			return m.switchToSearchTab()
		}
	case "l", "right", "2":
		if m.activeProvider != nil && m.activeProvider.Capabilities().CanBrowse && m.activeTab == tabSearch {
			return m.switchToBrowseTab()
		}
	case "s":
		// Cycle through the sorts the active provider supports
		if m.activeTab == tabBrowse && m.activeProvider != nil {
			m.cycleBrowseSort()
			m.isLoading = true
			return m, m.performBrowseCmd()
		}

	case "t":
		// Open the genre picker, fetching the provider's tag list on first use
		if m.activeTab == tabBrowse && m.activeProvider != nil && m.activeProvider.Capabilities().HasTags {
			return m.openTagPicker()
		}

	case "a":
		// Quick "all genres" shortcut while a tag filter is applied
		if m.activeTab == tabBrowse && m.activeTag != nil {
			return m.clearActiveTag()
		}

	case "j", "J", "down", "ctrl+n":
		if m.searchCursor < len(m.searchResults)-1 {
			m.searchCursor++
		}
	case "k", "K", "up", "ctrl+p":
		if m.searchCursor > 0 {
			m.searchCursor--
		}
	case "g", "home":
		m.searchCursor = 0
	case "G", "end":
		if len(m.searchResults) > 0 {
			m.searchCursor = len(m.searchResults) - 1
		}
	case "ctrl+d":
		if len(m.searchResults) > 0 {
			m.searchCursor = min(m.searchCursor+8, len(m.searchResults)-1)
		}
	case "ctrl+u":
		m.searchCursor = max(0, m.searchCursor-8)
	case "ctrl+f", "pgdown":
		if len(m.searchResults) > 0 {
			m.searchCursor = min(m.searchCursor+14, len(m.searchResults)-1)
		}
	case "ctrl+b", "pgup":
		m.searchCursor = max(0, m.searchCursor-14)
	case "enter":
		return m.openSeriesAt(m.searchCursor)
	}
	return m, nil
}

func (m *Model) openQueueScreen() {
	if m.screen != screenQueue {
		m.previousScreen = m.screen
		m.screen = screenQueue
		m.queueCursor = 0
	}
}

func (m *Model) quitApp() (tea.Model, tea.Cmd) {
	if m.cancelFunc != nil {
		m.cancelFunc()
	}
	if !m.selectMode {
		_ = m.DumpQueue()
	}
	return m, tea.Quit
}

func (m *Model) switchToSearchTab() (tea.Model, tea.Cmd) {
	m.tagPickerOpen = false
	m.activeTab = tabSearch
	m.screen = screenSearch
	return m, nil
}

func (m *Model) switchToBrowseTab() (tea.Model, tea.Cmd) {
	if m.activeProvider == nil || !m.activeProvider.Capabilities().CanBrowse {
		return m, nil
	}
	m.textInput.Blur()
	m.tagPickerOpen = false
	m.activeTab = tabBrowse
	m.screen = screenBrowse
	m.isLoading = true
	return m, m.performBrowseCmd()
}

func (m *Model) openTagPicker() (tea.Model, tea.Cmd) {
	if m.activeProvider == nil || !m.activeProvider.Capabilities().HasTags {
		return m, nil
	}
	if cached, ok := m.tagsCache[m.activeProvider.ID()]; ok {
		m.tags = cached
		m.tagCursor = 0
		m.tagPickerOpen = true
		return m, nil
	}
	return m, m.fetchTagsCmd(m.activeProvider)
}

func (m *Model) applyTagAt(idx int) (tea.Model, tea.Cmd) {
	if idx < 0 || idx >= len(m.tags) {
		return m, nil
	}
	m.tagCursor = idx
	m.activeTag = &m.tags[idx]
	m.tagPickerOpen = false
	m.isLoading = true
	return m, m.performBrowseCmd()
}

func (m *Model) clearActiveTag() (tea.Model, tea.Cmd) {
	m.activeTag = nil
	m.tagPickerOpen = false
	m.isLoading = true
	return m, m.performBrowseCmd()
}

func (m *Model) openSeriesAt(idx int) (tea.Model, tea.Cmd) {
	if idx < 0 || idx >= len(m.searchResults) {
		return m, nil
	}
	selected := m.searchResults[idx]
	if m.selectMode {
		m.selectedURL = selected.Series.URL
		m.selectedSeries = &selected.Series
		if selected.Provider != nil {
			m.selectedProvider = selected.Provider.Name()
		}
		if m.searchCancel != nil {
			m.searchCancel()
		}
		if m.cancelFunc != nil {
			m.cancelFunc()
		}
		return m, tea.Quit
	}
	m.activeSeries = selected.Series
	m.activeProvider = selected.Provider
	m.screen = screenChapters
	m.isLoading = true
	return m, m.fetchChaptersCmd(selected.Provider, selected.Series)
}

func (m *Model) updateChapters(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "J", "down", "ctrl+n":
		if m.chapterCursor < len(m.chapters)-1 {
			m.chapterCursor++
		}
	case "k", "K", "up", "ctrl+p":
		if m.chapterCursor > 0 {
			m.chapterCursor--
		}
	case "g", "home":
		m.chapterCursor = 0
	case "G", "end":
		if len(m.chapters) > 0 {
			m.chapterCursor = len(m.chapters) - 1
		}
	case "ctrl+d":
		if len(m.chapters) > 0 {
			m.chapterCursor = min(m.chapterCursor+8, len(m.chapters)-1)
		}
	case "ctrl+u":
		m.chapterCursor = max(0, m.chapterCursor-8)
	case "ctrl+f", "pgdown":
		if len(m.chapters) > 0 {
			m.chapterCursor = min(m.chapterCursor+14, len(m.chapters)-1)
		}
	case "ctrl+b", "pgup":
		m.chapterCursor = max(0, m.chapterCursor-14)
	case "space", " ":
		// Toggle chapter selection for batch download
		if len(m.chapters) > 0 {
			ch := m.chapters[m.chapterCursor]
			key := chapterKey(ch)
			m.selectedChapters[key] = !m.selectedChapters[key]
		}
	case "a", "tab":
		m.toggleSelectMissingChapters()
	case "d", "enter":
		return m.queueSelectedChapters()
	}
	return m, nil
}

func (m *Model) toggleSelectMissingChapters() {
	// Select / Deselect missing (un-downloaded) chapters
	var missingCount int
	var missingSelected int
	for _, ch := range m.chapters {
		k := chapterKey(ch)
		if m.downloadedChapters[k] == "" {
			missingCount++
			if m.selectedChapters[k] {
				missingSelected++
			}
		}
	}

	if missingCount > 0 {
		if missingSelected == missingCount {
			// All missing chapters are currently selected -> deselect all
			m.selectedChapters = make(map[string]bool)
		} else {
			// Select all missing chapters
			m.selectedChapters = make(map[string]bool)
			for _, ch := range m.chapters {
				k := chapterKey(ch)
				if m.downloadedChapters[k] == "" {
					m.selectedChapters[k] = true
				}
			}
		}
	} else {
		// All chapters are already downloaded: fallback to standard toggle all
		allSelected := len(m.selectedChapters) == len(m.chapters)
		m.selectedChapters = make(map[string]bool)
		if !allSelected {
			for _, ch := range m.chapters {
				m.selectedChapters[chapterKey(ch)] = true
			}
		}
	}
}

func (m *Model) updateQueue(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	visible := m.filteredQueue()

	switch msg.String() {
	case "j", "J", "down", "ctrl+n":
		if m.queueCursor < len(visible)-1 {
			m.queueCursor++
		}
	case "k", "K", "up", "ctrl+p":
		if m.queueCursor > 0 {
			m.queueCursor--
		}
	case "g", "home":
		m.queueCursor = 0
	case "G", "end":
		if len(visible) > 0 {
			m.queueCursor = len(visible) - 1
		}
	case "ctrl+d":
		if len(visible) > 0 {
			m.queueCursor = min(m.queueCursor+8, len(visible)-1)
		}
	case "ctrl+u":
		m.queueCursor = max(0, m.queueCursor-8)
	case "ctrl+f", "pgdown":
		if len(visible) > 0 {
			m.queueCursor = min(m.queueCursor+14, len(visible)-1)
		}
	case "ctrl+b", "pgup":
		m.queueCursor = max(0, m.queueCursor-14)
	case "f":
		m.hideCompleted = !m.hideCompleted
		if m.queueCursor >= len(m.filteredQueue()) {
			m.queueCursor = 0
		}
	case "c":
		return m.clearCompletedQueue()
	case "x", "delete", "backspace":
		if len(visible) == 0 || m.queueCursor < 0 || m.queueCursor >= len(visible) {
			return m, nil
		}
		return m.cancelQueueItem(visible[m.queueCursor])
	case "X":
		if len(visible) == 0 || m.queueCursor < 0 || m.queueCursor >= len(visible) {
			return m, nil
		}
		return m.cancelQueueSeries(visible[m.queueCursor])
	case "r":
		return m.resumeFailedDownloads()
	}
	return m, nil
}

func (m *Model) clearCompletedQueue() (tea.Model, tea.Cmd) {
	var remaining []*QueueItem
	for _, item := range m.queue {
		if item.Status != StatusCompleted {
			remaining = append(remaining, item)
		} else {
			if m.completedQueueIDs == nil {
				m.completedQueueIDs = make(map[string]bool)
			}
			m.completedQueueIDs[item.ID] = true
		}
	}
	m.queue = remaining
	m.queueCursor = 0
	m.statusMsg = "Cleared completed downloads"
	return m, dumpQueueAsyncCmd(m.queue, m.completedQueueIDs)
}

func (m *Model) resumeFailedDownloads() (tea.Model, tea.Cmd) {
	resumed := 0
	for _, item := range m.queue {
		if item.Status == StatusFailed {
			item.Status = StatusQueued
			item.ErrorMessage = ""
			resumed++
		}
	}
	m.statusMsg = fmt.Sprintf("Resumed %d download(s)", resumed)
	return m.startNextDownload()
}

func sameQueueSeries(a, b *QueueItem) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Provider != nil && b.Provider != nil && a.Provider.ID() != b.Provider.ID() {
		return false
	}
	if a.Series.ID != "" && b.Series.ID != "" {
		return a.Series.ID == b.Series.ID
	}
	if a.Series.URL != "" && b.Series.URL != "" {
		return a.Series.URL == b.Series.URL
	}
	return a.Series.Title == b.Series.Title
}

func (m *Model) cancelQueueItem(target *QueueItem) (tea.Model, tea.Cmd) {
	if target == nil {
		return m, nil
	}
	if target.Status == StatusCompleted {
		m.statusMsg = "Chapter already completed (press 'c' to clear completed)"
		return m, nil
	}

	if target.cancelFunc != nil {
		target.cancelFunc()
		target.cancelFunc = nil
	}
	if m.completedQueueIDs == nil {
		m.completedQueueIDs = make(map[string]bool)
	}
	m.completedQueueIDs[target.ID] = true

	remaining := make([]*QueueItem, 0, len(m.queue))
	for _, item := range m.queue {
		if item.ID != target.ID {
			remaining = append(remaining, item)
		}
	}
	m.queue = remaining
	if visLen := len(m.filteredQueue()); visLen == 0 {
		m.queueCursor = 0
	} else if m.queueCursor >= visLen {
		m.queueCursor = visLen - 1
	}

	m.statusMsg = fmt.Sprintf("Cancelled: %s (%s)", target.Chapter.Title, target.Series.Title)
	nextModel, nextCmd := m.startNextDownload()
	return nextModel, tea.Batch(dumpQueueAsyncCmd(m.queue, m.completedQueueIDs), nextCmd)
}

func (m *Model) cancelQueueSeries(target *QueueItem) (tea.Model, tea.Cmd) {
	if target == nil {
		return m, nil
	}
	if m.completedQueueIDs == nil {
		m.completedQueueIDs = make(map[string]bool)
	}

	cancelled := 0
	remaining := make([]*QueueItem, 0, len(m.queue))
	for _, item := range m.queue {
		if sameQueueSeries(item, target) && item.Status != StatusCompleted {
			if item.cancelFunc != nil {
				item.cancelFunc()
				item.cancelFunc = nil
			}
			m.completedQueueIDs[item.ID] = true
			cancelled++
			continue
		}
		remaining = append(remaining, item)
	}
	if cancelled == 0 {
		m.statusMsg = fmt.Sprintf("No pending downloads to cancel for %s", target.Series.Title)
		return m, nil
	}

	m.queue = remaining
	if visLen := len(m.filteredQueue()); visLen == 0 {
		m.queueCursor = 0
	} else if m.queueCursor >= visLen {
		m.queueCursor = visLen - 1
	}

	m.statusMsg = fmt.Sprintf("Cancelled %d download(s) for %s", cancelled, target.Series.Title)
	nextModel, nextCmd := m.startNextDownload()
	return nextModel, tea.Batch(dumpQueueAsyncCmd(m.queue, m.completedQueueIDs), nextCmd)
}

func (m *Model) startNextDownload() (tea.Model, tea.Cmd) {
	activePerProvider := make(map[string]int)
	for _, item := range m.queue {
		if item.Status == StatusDownloading && item.Provider != nil {
			activePerProvider[item.Provider.ID()]++
		}
	}

	var cmds []tea.Cmd
	for _, item := range m.queue {
		if item.Status == StatusQueued && item.Provider != nil {
			provID := item.Provider.ID()
			limit := m.downloader.ProviderWorkersFor(item.Provider)
			if activePerProvider[provID] < limit {
				item.Status = StatusDownloading
				itemCtx, itemCancel := context.WithCancel(m.ctx)
				item.cancelFunc = itemCancel
				activePerProvider[provID]++
				targetItem := item
				cmds = append(cmds, func() tea.Msg {
					defer itemCancel()
					outputDir := targetItem.OutputDir
					if outputDir == "" {
						outputDir = m.outputDir
					}
					seriesDir := targetItem.SeriesDir
					if seriesDir == "" {
						seriesDir = m.seriesDir
					}
					res, err := m.downloader.DownloadChapter(
						itemCtx,
						targetItem.Provider,
						targetItem.Series,
						targetItem.Chapter,
						downloader.DownloadOptions{
							OutputDir: outputDir,
							SeriesDir: seriesDir,
						},
					)
					var skipped bool
					var destPath string
					if res != nil {
						skipped = res.Skipped
						destPath = res.FilePath
					}
					return queueDownloadFinishedMsg{
						itemID:  targetItem.ID,
						err:     err,
						skipped: skipped,
						path:    destPath,
						chapter: targetItem.Chapter,
						series:  targetItem.Series,
					}
				})
			}
		}
	}

	hasDownloading := false
	for _, item := range m.queue {
		if item.Status == StatusDownloading {
			hasDownloading = true
			break
		}
	}
	m.isDownloading = hasDownloading

	if len(cmds) == 0 {
		return m, nil
	}
	return m, tea.Batch(cmds...)
}

func (m *Model) performSearchCmd(query string) tea.Cmd {
	if m.searchCancel != nil {
		m.searchCancel()
	}

	searchCtx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel

	var targetProviders []provider.Provider
	if m.activeProvider != nil {
		targetProviders = []provider.Provider{m.activeProvider}
	} else {
		for _, p := range m.providers {
			if m.selectedProviders[p.ID()] {
				targetProviders = append(targetProviders, p)
			}
		}
	}

	m.searchResults = nil
	m.searchCursor = 0
	m.pendingSearches = len(targetProviders)
	m.isLoading = len(targetProviders) > 0

	var cmds []tea.Cmd
	if m.isLoading {
		cmds = append(cmds, m.spinner.Tick)
	}

	for _, p := range targetProviders {
		prov := p
		cmds = append(cmds, func() tea.Msg {
			pCtx, pCancel := context.WithTimeout(searchCtx, 6*time.Second)
			defer pCancel()

			seriesList, err := prov.Search(pCtx, query)
			return providerSearchChunkMsg{
				provider: prov,
				results:  seriesList,
				err:      err,
			}
		})
	}

	return tea.Batch(cmds...)
}

func (m *Model) performBrowseCmd() tea.Cmd {
	return func() tea.Msg {
		if m.activeProvider == nil {
			return searchResultMsg{}
		}

		seriesList, err := m.activeProvider.Browse(m.ctx, provider.BrowseOptions{
			Tag:  m.activeTag,
			Sort: m.browseSort,
			Page: 1,
		})
		if err != nil {
			return searchResultMsg{err: err}
		}

		var results []searchResultItem
		for _, s := range seriesList {
			results = append(results, searchResultItem{
				Provider: m.activeProvider,
				Series:   s,
			})
		}
		return searchResultMsg{results: results}
	}
}

// cycleBrowseSort advances m.browseSort to the next order the active provider
// supports, wrapping to the first one. Providers that declare no sorts fall back
// to the Popular/Recent pair.
func (m *Model) cycleBrowseSort() {
	sorts := []domain.SortOrder{domain.SortPopular, domain.SortRecent}
	if m.activeProvider != nil {
		if declared := m.activeProvider.Capabilities().SupportedSorts; len(declared) > 0 {
			sorts = declared
		}
	}

	next := sorts[0]
	for i, s := range sorts {
		if s == m.browseSort {
			next = sorts[(i+1)%len(sorts)]
			break
		}
	}
	m.browseSort = next
}

func (m *Model) fetchChaptersCmd(p provider.Provider, s domain.Series) tea.Cmd {
	cacheKey := fmt.Sprintf("%s:%s", p.ID(), s.ID)
	if cached, ok := m.chapterCache[cacheKey]; ok && len(cached) > 0 {
		return func() tea.Msg {
			return chaptersResultMsg{chapters: cached, cacheKey: cacheKey}
		}
	}

	return func() tea.Msg {
		chapters, er := p.GetChapters(m.ctx, s)
		return chaptersResultMsg{chapters: chapters, err: er, cacheKey: cacheKey}
	}
}

func (m *Model) fetchTagsCmd(p provider.Provider) tea.Cmd {
	return func() tea.Msg {
		tags, er := p.GetTags(m.ctx)
		return tagsResultMsg{providerID: p.ID(), tags: tags, err: er}
	}
}
