package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
)

// QueueSyncInterval controls how often a running TUI polls queue.json for
// chapters queued by another Labrador instance. Set to 0 to disable polling.
var QueueSyncInterval = 2 * time.Second

var queueFileMu sync.Mutex

// SavedQueueItem is the serialized representation of a download queue item.
type SavedQueueItem struct {
	ID           string          `json:"id"`
	ProviderID   string          `json:"provider_id"`
	ProviderName string          `json:"provider_name"`
	Series       domain.Series   `json:"series"`
	Chapter      domain.Chapter  `json:"chapter"`
	Status       QueueItemStatus `json:"status"`
	AddedAt      time.Time       `json:"added_at"`
	ErrorMessage string          `json:"error_message,omitempty"`
	OutputDir    string          `json:"output_dir,omitempty"`
	SeriesDir    string          `json:"series_dir,omitempty"`
}

func getCacheFilePath() string {
	cacheDir := os.Getenv("XDG_CACHE_HOME")
	if cacheDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			cacheDir = "/tmp/labrador"
		} else {
			cacheDir = filepath.Join(home, ".cache", "labrador")
		}
	} else {
		cacheDir = filepath.Join(cacheDir, "labrador")
	}
	_ = os.MkdirAll(cacheDir, 0755)
	return filepath.Join(cacheDir, "queue.json")
}

func snapshotPendingQueue(queue []*QueueItem) []SavedQueueItem {
	toSave := make([]SavedQueueItem, 0, len(queue))
	for _, item := range queue {
		if item.Status == StatusCompleted || item.Provider == nil {
			continue
		}
		status := item.Status
		if status == StatusDownloading {
			status = StatusQueued
		}
		toSave = append(toSave, SavedQueueItem{
			ID:           item.ID,
			ProviderID:   item.Provider.ID(),
			ProviderName: item.Provider.Name(),
			Series:       item.Series,
			Chapter:      item.Chapter,
			Status:       status,
			AddedAt:      item.AddedAt,
			ErrorMessage: item.ErrorMessage,
			OutputDir:    item.OutputDir,
			SeriesDir:    item.SeriesDir,
		})
	}
	return toSave
}

func cloneStringSet(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]bool, len(src))
	for k, v := range src {
		if v {
			dst[k] = true
		}
	}
	return dst
}

// persistQueue merges local pending items with any unseen pending items already
// written to queue.json by another Labrador instance, drops items in completed,
// and atomically replaces queue.json (or removes it when nothing remains).
func persistQueue(local []SavedQueueItem, completed map[string]bool) error {
	queueFileMu.Lock()
	defer queueFileMu.Unlock()

	cacheFile := getCacheFilePath()

	merged := make([]SavedQueueItem, 0, len(local))
	seen := make(map[string]bool, len(local))
	for _, item := range local {
		if seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		merged = append(merged, item)
	}

	if existingData, err := os.ReadFile(cacheFile); err == nil {
		var onDisk []SavedQueueItem
		if err := json.Unmarshal(existingData, &onDisk); err == nil {
			for _, item := range onDisk {
				if seen[item.ID] || completed[item.ID] {
					continue
				}
				seen[item.ID] = true
				merged = append(merged, item)
			}
		}
	}

	if len(merged) == 0 {
		if err := os.Remove(cacheFile); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}

	data, err := json.Marshal(merged)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(cacheFile), "queue-*.tmp")
	if err != nil {
		return os.WriteFile(cacheFile, data, 0644)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, cacheFile); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// DumpQueue persists non-completed queue items to ~/.cache/labrador/queue.json synchronously (for app shutdown).
func (m *Model) DumpQueue() error {
	return persistQueue(snapshotPendingQueue(m.queue), cloneStringSet(m.completedQueueIDs))
}

// dumpQueueAsyncCmd persists queue state in a background goroutine so it never blocks the TUI loop.
func dumpQueueAsyncCmd(queue []*QueueItem, completed map[string]bool) tea.Cmd {
	local := snapshotPendingQueue(queue)
	doneSet := cloneStringSet(completed)

	return func() tea.Msg {
		_ = persistQueue(local, doneSet)
		return nil
	}
}

// SyncPersistedQueue merges any unseen queued items from ~/.cache/labrador/queue.json
// into m.queue and returns the number of newly added items.
func (m *Model) SyncPersistedQueue() int {
	queueFileMu.Lock()
	cacheFile := getCacheFilePath()
	data, err := os.ReadFile(cacheFile)
	queueFileMu.Unlock()
	if err != nil {
		return 0
	}

	var saved []SavedQueueItem
	if err := json.Unmarshal(data, &saved); err != nil {
		return 0
	}

	existing := make(map[string]bool, len(m.queue))
	for _, item := range m.queue {
		existing[item.ID] = true
	}

	added := 0
	for _, s := range saved {
		if existing[s.ID] || m.completedQueueIDs[s.ID] {
			continue
		}
		existing[s.ID] = true

		prov, ok := m.registry.Get(s.ProviderID)
		if !ok {
			// Fallback provider stub if not in registry
			prov = &fallbackProvider{id: s.ProviderID, name: s.ProviderName}
		}

		m.queue = append(m.queue, &QueueItem{
			ID:           s.ID,
			Provider:     prov,
			Series:       s.Series,
			Chapter:      s.Chapter,
			Status:       StatusQueued,
			AddedAt:      s.AddedAt,
			ErrorMessage: s.ErrorMessage,
			OutputDir:    s.OutputDir,
			SeriesDir:    s.SeriesDir,
		})
		added++
	}
	return added
}

// LoadPersistedQueue restores queued items from ~/.cache/labrador/queue.json.
func (m *Model) LoadPersistedQueue() {
	m.SyncPersistedQueue()
}

func queueSyncTickCmd() tea.Cmd {
	return tea.Tick(QueueSyncInterval, func(time.Time) tea.Msg {
		return queueSyncTickMsg{}
	})
}

type fallbackProvider struct {
	id   string
	name string
}

func (f *fallbackProvider) ID() string                          { return f.id }
func (f *fallbackProvider) Name() string                        { return f.name }
func (f *fallbackProvider) Capabilities() provider.Capabilities { return provider.Capabilities{} }
func (f *fallbackProvider) MatchesURL(_ string) bool            { return false }
func (f *fallbackProvider) Search(_ context.Context, _ string) ([]domain.Series, error) {
	return nil, nil
}
func (f *fallbackProvider) Browse(_ context.Context, _ provider.BrowseOptions) ([]domain.Series, error) {
	return nil, nil
}
func (f *fallbackProvider) GetTags(_ context.Context) ([]domain.Tag, error) { return nil, nil }
func (f *fallbackProvider) GetChapters(_ context.Context, _ domain.Series) ([]domain.Chapter, error) {
	return nil, nil
}
func (f *fallbackProvider) GetPages(_ context.Context, _ domain.Chapter) ([]domain.Page, error) {
	return nil, nil
}
