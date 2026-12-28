package tui

import (
	"context"
	"os"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
)

type stubTextProvider struct {
	id   string
	name string
}

func (s *stubTextProvider) ID() string   { return s.id }
func (s *stubTextProvider) Name() string { return s.name }
func (s *stubTextProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		CanSearch:              true,
		Media:                  domain.MediaText,
		MaxConcurrentDownloads: 1,
	}
}
func (s *stubTextProvider) MatchesURL(string) bool { return true }
func (s *stubTextProvider) Search(context.Context, string) ([]domain.Series, error) {
	return nil, nil
}
func (s *stubTextProvider) Browse(context.Context, provider.BrowseOptions) ([]domain.Series, error) {
	return nil, nil
}
func (s *stubTextProvider) GetTags(context.Context) ([]domain.Tag, error) { return nil, nil }
func (s *stubTextProvider) GetChapters(context.Context, domain.Series) ([]domain.Chapter, error) {
	return nil, nil
}
func (s *stubTextProvider) GetPages(context.Context, domain.Chapter) ([]domain.Page, error) {
	return nil, nil
}
func (s *stubTextProvider) GetChapterText(context.Context, domain.Chapter) (string, error) {
	return "Chapter prose.", nil
}

func TestCrossInstanceQueueSync_PicksUpAndDownloadsExternalItems(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	outDir := t.TempDir()

	prov := &stubTextProvider{id: "novel", name: "Novel"}
	reg := provider.NewRegistry()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	instA := NewModel(reg, downloader.New(nil), ctxA, cancelA)
	instA.outputDir = outDir

	// Instance B opens, queues two chapters, and closes (DumpQueue).
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	instB := NewModel(reg, downloader.New(nil), ctxB, cancelB)
	instB.queue = []*QueueItem{
		{
			ID:        "novel:s1:c1",
			Provider:  prov,
			Series:    domain.Series{ID: "s1", Title: "Shared Novel"},
			Chapter:   domain.Chapter{ID: "c1", Title: "Chapter 1"},
			Status:    StatusDownloading, // B was downloading when closed
			AddedAt:   time.Now(),
			OutputDir: outDir,
		},
		{
			ID:        "novel:s1:c2",
			Provider:  prov,
			Series:    domain.Series{ID: "s1", Title: "Shared Novel"},
			Chapter:   domain.Chapter{ID: "c2", Title: "Chapter 2"},
			Status:    StatusQueued,
			AddedAt:   time.Now(),
			OutputDir: outDir,
		},
	}
	if err := instB.DumpQueue(); err != nil {
		t.Fatalf("instance B DumpQueue failed: %v", err)
	}

	// Instance A receives a periodic sync tick and catches both chapters.
	nextModel, cmd := instA.Update(queueSyncTickMsg{})
	a := nextModel.(*Model)
	if len(a.queue) != 2 {
		t.Fatalf("instance A queue len = %d, want 2", len(a.queue))
	}
	if a.queue[0].Status != StatusDownloading {
		t.Fatalf("expected first picked-up item to start downloading, got %s", a.queue[0].Status)
	}
	if a.queue[1].Status != StatusQueued {
		t.Fatalf("expected second picked-up item to stay queued (MaxConcurrentDownloads=1), got %s", a.queue[1].Status)
	}
	if cmd == nil {
		t.Fatalf("expected download + tick command batch from sync tick")
	}

	// A second sync tick must not duplicate already-known items.
	if added := a.SyncPersistedQueue(); added != 0 {
		t.Fatalf("second SyncPersistedQueue added %d duplicate items, want 0", added)
	}
}

func TestCrossInstanceQueueSync_DumpPreservesUnseenExternalItems(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	prov := &stubTextProvider{id: "novel", name: "Novel"}
	reg := provider.NewRegistry()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	instA := NewModel(reg, downloader.New(nil), ctx, cancel)
	instB := NewModel(reg, downloader.New(nil), ctx, cancel)

	// Instance B writes chapter 2 to queue.json and exits.
	instB.queue = []*QueueItem{
		{
			ID:       "novel:s1:c2",
			Provider: prov,
			Series:   domain.Series{ID: "s1", Title: "Shared Novel"},
			Chapter:  domain.Chapter{ID: "c2", Title: "Chapter 2"},
			Status:   StatusQueued,
			AddedAt:  time.Now(),
		},
	}
	if err := instB.DumpQueue(); err != nil {
		t.Fatalf("instance B DumpQueue failed: %v", err)
	}

	// Instance A finishes its own chapter 1 before syncing, then dumps its queue.
	instA.queue = []*QueueItem{
		{
			ID:       "novel:s1:c1",
			Provider: prov,
			Series:   domain.Series{ID: "s1", Title: "Shared Novel"},
			Chapter:  domain.Chapter{ID: "c1", Title: "Chapter 1"},
			Status:   StatusCompleted,
			AddedAt:  time.Now(),
		},
	}
	instA.completedQueueIDs["novel:s1:c1"] = true
	if err := instA.DumpQueue(); err != nil {
		t.Fatalf("instance A DumpQueue failed: %v", err)
	}

	// Chapter 2 written by B must still be in queue.json and picked up by A.
	if added := instA.SyncPersistedQueue(); added != 1 {
		t.Fatalf("instance A SyncPersistedQueue added %d, want 1 (unseen item from B)", added)
	}

	// Once A completes chapter 2 and dumps, queue.json should be removed.
	instA.queue[1].Status = StatusCompleted
	instA.completedQueueIDs["novel:s1:c2"] = true
	if err := instA.DumpQueue(); err != nil {
		t.Fatalf("instance A final DumpQueue failed: %v", err)
	}
	if _, err := os.Stat(getCacheFilePath()); !os.IsNotExist(err) {
		t.Fatalf("expected queue.json to be removed after all items completed, stat err = %v", err)
	}
}

func TestQueueCancelSingleChapter(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	prov := &stubTextProvider{id: "novel", name: "Novel"}
	reg := provider.NewRegistry()
	_ = reg.Register(prov)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := NewModel(reg, downloader.New(nil), ctx, cancel)
	m.screen = screenQueue

	cancelledCh1 := false
	m.queue = []*QueueItem{
		{
			ID:         "novel:s1:c1",
			Provider:   prov,
			Series:     domain.Series{ID: "s1", Title: "Series A"},
			Chapter:    domain.Chapter{ID: "c1", Title: "Chapter 1"},
			Status:     StatusDownloading,
			cancelFunc: func() { cancelledCh1 = true },
		},
		{
			ID:       "novel:s1:c2",
			Provider: prov,
			Series:   domain.Series{ID: "s1", Title: "Series A"},
			Chapter:  domain.Chapter{ID: "c2", Title: "Chapter 2"},
			Status:   StatusQueued,
		},
	}
	m.queueCursor = 0

	// Press 'x' to cancel the downloading chapter 1.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	got := next.(*Model)
	if !cancelledCh1 {
		t.Fatalf("expected in-flight chapter cancelFunc to be called")
	}
	if len(got.queue) != 1 || got.queue[0].ID != "novel:s1:c2" {
		t.Fatalf("expected only chapter 2 to remain, got %+v", got.queue)
	}
	if !got.completedQueueIDs["novel:s1:c1"] {
		t.Fatalf("expected cancelled chapter ID to be recorded in completedQueueIDs")
	}
	// Freed worker slot should immediately start chapter 2.
	if got.queue[0].Status != StatusDownloading {
		t.Fatalf("expected chapter 2 to start downloading after slot freed, got %s", got.queue[0].Status)
	}
}

func TestQueueCancelBySeries(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	prov := &stubTextProvider{id: "novel", name: "Novel"}
	reg := provider.NewRegistry()
	_ = reg.Register(prov)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := NewModel(reg, downloader.New(nil), ctx, cancel)
	m.screen = screenQueue

	cancelledInFlight := false
	m.queue = []*QueueItem{
		{
			ID:       "novel:s1:c0",
			Provider: prov,
			Series:   domain.Series{ID: "s1", Title: "Series A"},
			Chapter:  domain.Chapter{ID: "c0", Title: "Chapter 0"},
			Status:   StatusCompleted,
		},
		{
			ID:         "novel:s1:c1",
			Provider:   prov,
			Series:     domain.Series{ID: "s1", Title: "Series A"},
			Chapter:    domain.Chapter{ID: "c1", Title: "Chapter 1"},
			Status:     StatusDownloading,
			cancelFunc: func() { cancelledInFlight = true },
		},
		{
			ID:       "novel:s1:c2",
			Provider: prov,
			Series:   domain.Series{ID: "s1", Title: "Series A"},
			Chapter:  domain.Chapter{ID: "c2", Title: "Chapter 2"},
			Status:   StatusQueued,
		},
		{
			ID:       "novel:s2:c1",
			Provider: prov,
			Series:   domain.Series{ID: "s2", Title: "Series B"},
			Chapter:  domain.Chapter{ID: "c1", Title: "Chapter 1"},
			Status:   StatusQueued,
		},
	}
	m.queueCursor = 2 // highlighted on Series A Chapter 2

	// Press 'X' to cancel all pending/in-flight downloads for Series A.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'X', Text: "X"})
	got := next.(*Model)
	if !cancelledInFlight {
		t.Fatalf("expected in-flight download for Series A to be cancelled")
	}
	if len(got.queue) != 2 {
		t.Fatalf("expected Series A completed + Series B queued to remain, got %d items", len(got.queue))
	}
	if got.queue[0].ID != "novel:s1:c0" || got.queue[1].ID != "novel:s2:c1" {
		t.Fatalf("unexpected remaining items: %s, %s", got.queue[0].ID, got.queue[1].ID)
	}
	if got.queue[1].Status != StatusDownloading {
		t.Fatalf("expected Series B Chapter 1 to start downloading, got %s", got.queue[1].Status)
	}
}
