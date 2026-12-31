package tui

import (
	"fmt"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/omarys/labrador/internal/domain"
)

type touchAction string

const (
	actionNone                touchAction = ""
	actionOpenQueue           touchAction = "open_queue"
	actionBack                touchAction = "back"
	actionQuit                touchAction = "quit"
	actionSelectProvider      touchAction = "select_provider"
	actionToggleProvider      touchAction = "toggle_provider"
	actionConfirmProviders    touchAction = "confirm_providers"
	actionTabSearch           touchAction = "tab_search"
	actionTabBrowse           touchAction = "tab_browse"
	actionFocusSearch         touchAction = "focus_search"
	actionSelectSeries        touchAction = "select_series"
	actionOpenSeries          touchAction = "open_series"
	actionCycleSort           touchAction = "cycle_sort"
	actionOpenTags            touchAction = "open_tags"
	actionClearTag            touchAction = "clear_tag"
	actionSelectTag           touchAction = "select_tag"
	actionApplyTag            touchAction = "apply_tag"
	actionCloseTags           touchAction = "close_tags"
	actionSelectChapter       touchAction = "select_chapter"
	actionToggleChapter       touchAction = "toggle_chapter"
	actionToggleMissingChaps  touchAction = "toggle_missing_chapters"
	actionDownloadChapters    touchAction = "download_chapters"
	actionSelectQueueItem     touchAction = "select_queue_item"
	actionResumeQueue         touchAction = "resume_queue"
	actionCancelQueueItem     touchAction = "cancel_queue_item"
	actionToggleQueueFilter   touchAction = "toggle_queue_filter"
	actionClearCompletedQueue touchAction = "clear_completed_queue"
)

type hitZone struct {
	x1, y1, x2, y2 int
	action         touchAction
	index          int
}

type touchButton struct {
	label  string
	action touchAction
}

func (m *Model) addHitZone(x1, y1, x2, y2 int, action touchAction, index int) {
	if x2 < x1 || y2 < y1 {
		return
	}
	m.hitZones = append(m.hitZones, hitZone{
		x1:     x1,
		y1:     y1,
		x2:     x2,
		y2:     y2,
		action: action,
		index:  index,
	})
}

func (m *Model) hitTest(x, y int) (hitZone, bool) {
	for i := len(m.hitZones) - 1; i >= 0; i-- {
		z := m.hitZones[i]
		if x >= z.x1 && x <= z.x2 && y >= z.y1 && y <= z.y2 {
			return z, true
		}
	}
	return hitZone{}, false
}

// handleMouse processes touch taps, clicks, and scroll wheel events from foot and other modern terminals.
func (m *Model) handleMouse(raw tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg := raw.(type) {
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			switch m.screen {
			case screenProviders:
				if m.providerCursor > 0 {
					m.providerCursor--
				}
			case screenSearch:
				if m.searchCursor > 0 {
					m.searchCursor--
				}
			case screenBrowse:
				if m.tagPickerOpen {
					if m.tagCursor > 0 {
						m.tagCursor--
					}
				} else if m.searchCursor > 0 {
					m.searchCursor--
				}
			case screenChapters:
				if m.chapterCursor > 0 {
					m.chapterCursor--
				}
			case screenQueue:
				if m.queueCursor > 0 {
					m.queueCursor--
				}
			}
		case tea.MouseWheelDown:
			switch m.screen {
			case screenProviders:
				if m.providerCursor < len(m.providers)-1 {
					m.providerCursor++
				}
			case screenSearch:
				if m.searchCursor < len(m.searchResults)-1 {
					m.searchCursor++
				}
			case screenBrowse:
				if m.tagPickerOpen {
					if m.tagCursor < len(m.tags)-1 {
						m.tagCursor++
					}
				} else if m.searchCursor < len(m.searchResults)-1 {
					m.searchCursor++
				}
			case screenChapters:
				if m.chapterCursor < len(m.chapters)-1 {
					m.chapterCursor++
				}
			case screenQueue:
				visible := m.filteredQueue()
				if m.queueCursor < len(visible)-1 {
					m.queueCursor++
				}
			}
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return m, nil
		}

		now := time.Now()
		isDoubleTap := now.Sub(m.lastClickTime) < 450*time.Millisecond && m.lastClickRow == msg.Y
		m.lastClickTime = now
		m.lastClickRow = msg.Y

		if len(m.hitZones) == 0 {
			m.View()
		}

		if z, ok := m.hitTest(msg.X, msg.Y); ok {
			return m.dispatchTouchAction(z, isDoubleTap)
		}
	}
	return m, nil
}

func (m *Model) dispatchTouchAction(z hitZone, isDoubleTap bool) (tea.Model, tea.Cmd) {
	if z.action != actionFocusSearch && m.textInput.Focused() {
		m.textInput.Blur()
	}

	switch z.action {
	case actionOpenQueue:
		m.openQueueScreen()
		return m, nil

	case actionBack:
		if m.screen == screenQueue {
			m.screen = m.previousScreen
			return m, nil
		}
		return m.handleBack()

	case actionQuit:
		return m.quitApp()

	case actionSelectProvider:
		if z.index >= 0 && z.index < len(m.providers) {
			m.providerCursor = z.index
			m.toggleProviderAt(z.index)
		}
		return m, nil

	case actionToggleProvider:
		m.toggleProviderAt(m.providerCursor)
		return m, nil

	case actionConfirmProviders:
		return m.confirmProviders()

	case actionTabSearch:
		if m.activeProvider != nil && m.activeTab == tabBrowse {
			return m.switchToSearchTab()
		}
		return m, nil

	case actionTabBrowse:
		if m.activeProvider != nil && m.activeProvider.Capabilities().CanBrowse && m.activeTab == tabSearch {
			return m.switchToBrowseTab()
		}
		return m, nil

	case actionFocusSearch:
		m.activeTab = tabSearch
		m.screen = screenSearch
		m.textInput.Focus()
		return m, textinput.Blink

	case actionSelectSeries:
		if z.index >= 0 && z.index < len(m.searchResults) {
			if m.searchCursor == z.index && isDoubleTap {
				return m.openSeriesAt(z.index)
			}
			m.searchCursor = z.index
		}
		return m, nil

	case actionOpenSeries:
		return m.openSeriesAt(m.searchCursor)

	case actionCycleSort:
		if m.activeTab == tabBrowse && m.activeProvider != nil {
			m.cycleBrowseSort()
			m.isLoading = true
			return m, m.performBrowseCmd()
		}
		return m, nil

	case actionOpenTags:
		if m.activeTab == tabBrowse && m.activeProvider != nil && m.activeProvider.Capabilities().HasTags {
			return m.openTagPicker()
		}
		return m, nil

	case actionClearTag:
		if m.activeTab == tabBrowse {
			return m.clearActiveTag()
		}
		return m, nil

	case actionSelectTag:
		return m.applyTagAt(z.index)

	case actionApplyTag:
		return m.applyTagAt(m.tagCursor)

	case actionCloseTags:
		m.tagPickerOpen = false
		return m, nil

	case actionSelectChapter:
		if z.index >= 0 && z.index < len(m.chapters) {
			m.chapterCursor = z.index
			ch := m.chapters[z.index]
			key := chapterKey(ch)
			m.selectedChapters[key] = !m.selectedChapters[key]
		}
		return m, nil

	case actionToggleChapter:
		if len(m.chapters) > 0 && m.chapterCursor >= 0 && m.chapterCursor < len(m.chapters) {
			ch := m.chapters[m.chapterCursor]
			key := chapterKey(ch)
			m.selectedChapters[key] = !m.selectedChapters[key]
		}
		return m, nil

	case actionToggleMissingChaps:
		m.toggleSelectMissingChapters()
		return m, nil

	case actionDownloadChapters:
		return m.queueSelectedChapters()

	case actionSelectQueueItem:
		visible := m.filteredQueue()
		if z.index >= 0 && z.index < len(visible) {
			m.queueCursor = z.index
		}
		return m, nil

	case actionResumeQueue:
		return m.resumeFailedDownloads()

	case actionCancelQueueItem:
		visible := m.filteredQueue()
		if len(visible) > 0 && m.queueCursor >= 0 && m.queueCursor < len(visible) {
			return m.cancelQueueItem(visible[m.queueCursor])
		}
		return m, nil

	case actionToggleQueueFilter:
		m.hideCompleted = !m.hideCompleted
		if m.queueCursor >= len(m.filteredQueue()) {
			m.queueCursor = 0
		}
		return m, nil

	case actionClearCompletedQueue:
		return m.clearCompletedQueue()
	}

	return m, nil
}

func (m *Model) queueSelectedChapters() (tea.Model, tea.Cmd) {
	var toQueue []domain.Chapter
	for _, ch := range m.chapters {
		if m.selectedChapters[chapterKey(ch)] {
			toQueue = append(toQueue, ch)
		}
	}
	if len(toQueue) == 0 && len(m.chapters) > 0 {
		toQueue = append(toQueue, m.chapters[m.chapterCursor])
	}

	if len(toQueue) > 0 {
		for _, ch := range toQueue {
			chKey := chapterKey(ch)
			id := fmt.Sprintf("%s:%s:%s", m.activeProvider.ID(), m.activeSeries.ID, chKey)
			delete(m.completedQueueIDs, id)
			m.queue = append(m.queue, &QueueItem{
				ID:        id,
				Provider:  m.activeProvider,
				Series:    m.activeSeries,
				Chapter:   ch,
				Status:    StatusQueued,
				AddedAt:   time.Now(),
				OutputDir: m.outputDir,
				SeriesDir: m.seriesDir,
			})
		}
		m.statusMsg = fmt.Sprintf("Added %d chapter(s) to queue (press 'Q' to view)", len(toQueue))
		m.selectedChapters = make(map[string]bool)

		nextM, nextCmd := m.startNextDownload()
		return nextM, tea.Batch(dumpQueueAsyncCmd(m.queue, m.completedQueueIDs), nextCmd)
	}
	return m, nil
}
