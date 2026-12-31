package tui

import (
	"context"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
)

type screen int

const (
	screenProviders screen = iota
	screenSearch
	screenBrowse
	screenChapters
	screenQueue
)

type tabIndex int

const (
	tabSearch tabIndex = iota
	tabBrowse
)

type QueueItemStatus string

const (
	StatusQueued      QueueItemStatus = "QUEUED"
	StatusDownloading QueueItemStatus = "DOWNLOADING"
	StatusCompleted   QueueItemStatus = "DONE"
	StatusFailed      QueueItemStatus = "FAILED"
)

type QueueItem struct {
	ID           string
	Provider     provider.Provider
	Series       domain.Series
	Chapter      domain.Chapter
	Status       QueueItemStatus
	ErrorMessage string
	AddedAt      time.Time
	OutputDir    string
	SeriesDir    string
	cancelFunc   context.CancelFunc
}

// Async messages
type searchResultMsg struct {
	results []searchResultItem
	err     error
}

type chaptersResultMsg struct {
	chapters []domain.Chapter
	err      error
	cacheKey string
}

type tagsResultMsg struct {
	providerID string
	tags       []domain.Tag
	err        error
}

type providerSearchChunkMsg struct {
	provider provider.Provider
	results  []domain.Series
	err      error
}

type queueDownloadFinishedMsg struct {
	itemID  string
	err     error
	skipped bool
	path    string
	chapter domain.Chapter
	series  domain.Series
}

type searchResultItem struct {
	Provider provider.Provider
	Series   domain.Series
}

type Model struct {
	registry   *provider.Registry
	downloader *downloader.Downloader
	ctx        context.Context
	cancelFunc context.CancelFunc

	screen         screen
	previousScreen screen
	activeTab      tabIndex
	width          int
	height         int
	spinner        spinner.Model
	textInput      textinput.Model
	isLoading      bool
	statusMsg      string

	// Provider screen state
	providers         []provider.Provider
	providerCursor    int
	selectedProviders map[string]bool // multi-select with space

	// Active provider for single-provider view
	activeProvider provider.Provider

	// Search & Browse state
	searchResults []searchResultItem
	searchCursor  int
	browseSort    domain.SortOrder // one of the active provider's SupportedSorts

	tags          []domain.Tag // genre/tag list for the active provider
	tagCursor     int
	activeTag     *domain.Tag             // nil = no tag filter (all genres)
	tagPickerOpen bool                    // tag picker overlay visible
	tagsCache     map[string][]domain.Tag // providerID -> tags (lazily initialized)

	// Chapter screen state
	activeSeries     domain.Series
	chapters         []domain.Chapter
	chapterCursor    int
	selectedChapters map[string]bool // chapters queued for download

	// Queue screen state
	queue             []*QueueItem
	queueCursor       int
	isDownloading     bool
	hideCompleted     bool
	completedQueueIDs map[string]bool

	// Select mode (for Dewey interactive URL resolution)
	selectMode       bool
	selectedURL      string
	selectedSeries   *domain.Series
	selectedProvider string

	// Search streaming & cancellation
	searchCancel    context.CancelFunc
	pendingSearches int

	// In-memory chapter cache (providerID:seriesID -> chapters)
	chapterCache map[string][]domain.Chapter

	// Output directory for downloaded chapters
	outputDir          string
	seriesDir          string
	directChaptersMode bool
	downloadedChapters map[string]string

	// Touch / click tracking
	lastClickTime time.Time
	lastClickRow  int
	hitZones      []hitZone
}

// IsCompact returns true when terminal width is < 100 or portrait aspect ratio,
// indicating tablet/mobile/narrow viewing mode.
func (m *Model) IsCompact() bool {
	return m.width < 100 || (m.height > 0 && m.height > m.width)
}

func NewModel(reg *provider.Registry, dl *downloader.Downloader, ctx context.Context, cancel context.CancelFunc) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(draculaPink)

	ti := textinput.New()
	ti.Placeholder = "Type series title to search..."
	ti.Blur()

	providers := reg.All()

	// Default to active providers: mangakatana, mangadistrict, private_gallery, weebcentral
	preferred := map[string]bool{
		"mangakatana":     true,
		"mangadistrict":   true,
		"private_gallery": true,
		"weebcentral":     true,
	}
	selected := make(map[string]bool)
	for _, p := range providers {
		if preferred[p.ID()] {
			selected[p.ID()] = true
		}
	}

	return Model{
		registry:           reg,
		downloader:         dl,
		ctx:                ctx,
		cancelFunc:         cancel,
		screen:             screenProviders,
		previousScreen:     screenProviders,
		activeTab:          tabSearch,
		spinner:            s,
		textInput:          ti,
		providers:          providers,
		selectedProviders:  selected,
		selectedChapters:   make(map[string]bool),
		downloadedChapters: make(map[string]string),
		browseSort:         domain.SortPopular,
		queue:              make([]*QueueItem, 0),
		completedQueueIDs:  make(map[string]bool),
		chapterCache:       make(map[string][]domain.Chapter),
	}
}

// NewSelectModel initializes the model in selectMode. It opens on the provider
// screen so the caller's user can choose which providers to search; preselected
// provider ids are pre-checked, and when none of them match (or the list is
// empty) the default set is used.
func NewSelectModel(reg *provider.Registry, dl *downloader.Downloader, ctx context.Context, cancel context.CancelFunc, query string, preselected []string) Model {
	m := NewModel(reg, dl, ctx, cancel)
	m.selectMode = true
	m.screen = screenProviders
	m.previousScreen = screenProviders
	m.activeTab = tabSearch
	m.textInput.SetValue(query)
	m.textInput.Blur()
	m.isLoading = false

	searchable := func(p provider.Provider) bool { return p.Capabilities().CanSearch }

	m.selectedProviders = make(map[string]bool)
	for _, id := range preselected {
		for _, p := range m.providers {
			if p.ID() == id && searchable(p) {
				m.selectedProviders[p.ID()] = true
			}
		}
	}

	if len(m.selectedProviders) == 0 {
		preferred := map[string]bool{
			"mangakatana":     true,
			"mangadistrict":   true,
			"private_gallery": true,
			"weebcentral":     true,
		}
		for _, p := range m.providers {
			if preferred[p.ID()] && searchable(p) {
				m.selectedProviders[p.ID()] = true
			}
		}
	}
	if len(m.selectedProviders) == 0 {
		for _, p := range m.providers {
			if searchable(p) {
				m.selectedProviders[p.ID()] = true
			}
		}
	}

	// Park the cursor on the first checked provider so Enter acts on something
	// the user can see.
	for i, p := range m.providers {
		if m.selectedProviders[p.ID()] {
			m.providerCursor = i
			break
		}
	}

	return m
}

type startQueueProcessingMsg struct{}

type queueSyncTickMsg struct{}

func (m *Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.isLoading || m.isDownloading {
		cmds = append(cmds, m.spinner.Tick)
	}
	if len(m.queue) > 0 {
		cmds = append(cmds, func() tea.Msg {
			return startQueueProcessingMsg{}
		})
	}
	if !m.selectMode && QueueSyncInterval > 0 {
		cmds = append(cmds, queueSyncTickCmd())
	}
	if m.selectMode && m.textInput.Value() != "" {
		cmds = append(cmds, m.performSearchCmd(m.textInput.Value()))
	}
	if m.screen == screenChapters && m.activeProvider != nil {
		cmds = append(cmds, m.fetchChaptersCmd(m.activeProvider, m.activeSeries))
	}
	return tea.Batch(cmds...)
}
