package downloader

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omarys/labrador/internal/archive"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

const (
	DefaultProviderWorkers   = 3 // 3 concurrent workers per provider by default
	ThrottledProviderWorkers = 1 // Backed off to a single worker when throttled
	DefaultTimeout           = 30 * time.Second
	MaxRetries               = 3
)

var (
	ThrottleCooldown        = 30 * time.Second // Cooldown period before recovering back to DefaultProviderWorkers
	TextRetryBaseBackoff    = 3 * time.Second  // Base backoff when retrying non-429 throttled text chapter fetches
	RateLimitBasePause      = 15 * time.Second // Provider-wide pause on first HTTP 429 (doubles per consecutive 429)
	RateLimitMaxPause       = 2 * time.Minute  // Upper bound for progressive provider-wide 429 pause
	PreemptivePauseEvery    = 40               // Insert a breather pause every N completed downloads on paced providers
	PreemptivePauseDuration = 20 * time.Second // Duration of each preemptive breather pause
)

// DownloadOptions configures destination paths for downloads.
type DownloadOptions struct {
	OutputDir  string           // Directory to write <Series>/<Chapter>.cbz (or .md for text media)
	SeriesDir  string           // Explicit series directory (writes the chapter file directly inside it, no extra subfolder)
	OutputFile string           // Explicit file path (overrides OutputDir)
	Force      bool             // Overwrite existing files instead of skipping
	Media      domain.MediaType // Set from the provider's capabilities; empty means domain.MediaImage
}

// DownloadResult returns machine-readable details for Dewey and the CLI.
type DownloadResult struct {
	ProviderID     string   `json:"provider_id"`
	SeriesID       string   `json:"series_id"`
	SeriesTitle    string   `json:"series_title"`
	SeriesURL      string   `json:"series_url"`
	SeriesFetchURL string   `json:"series_fetch_url,omitempty"`
	ChapterID      string   `json:"chapter_id"`
	ChapterTitle   string   `json:"chapter_title"`
	ChapterNumber  *float64 `json:"chapter_number,omitempty"`
	ChapterURL     string   `json:"chapter_url"`
	FetchURL       string   `json:"fetch_url,omitempty"`
	FilePath       string   `json:"file_path"`
	PageCount      int      `json:"page_count"`
	Skipped        bool     `json:"skipped,omitempty"`
}

// ProviderThrottleState manages dynamic worker concurrency, rate-limit pauses,
// and preemptive batch pacing per provider.
type ProviderThrottleState struct {
	mu                 sync.Mutex
	maxWorkers         int
	workers            int
	activeWorkers      int
	isThrottled        bool
	lastThrottled      time.Time
	throttleStreak     int
	pausedUntil        time.Time
	nextRequest        time.Time
	completedDownloads int
	lastCompleted      time.Time
	notifyCh           chan struct{}
}

func (s *ProviderThrottleState) initLocked() {
	if s.maxWorkers <= 0 {
		s.maxWorkers = DefaultProviderWorkers
	}
	if s.workers == 0 || s.workers > s.maxWorkers {
		s.workers = s.maxWorkers
	}
	if s.notifyCh == nil {
		s.notifyCh = make(chan struct{})
	}
}

func (s *ProviderThrottleState) recoverLocked() {
	now := time.Now()
	if s.isThrottled && now.Sub(s.lastThrottled) >= ThrottleCooldown && !now.Before(s.pausedUntil) {
		s.workers = s.maxWorkers
		s.isThrottled = false
		s.throttleStreak = 0
	}
}

func (s *ProviderThrottleState) setMaxWorkers(max int) {
	if max <= 0 {
		max = DefaultProviderWorkers
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxWorkers == max {
		return
	}
	s.maxWorkers = max
	s.initLocked()
	if !s.isThrottled || s.workers > s.maxWorkers {
		s.workers = s.maxWorkers
	}
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
}

func (s *ProviderThrottleState) Workers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.recoverLocked()
	return s.workers
}

func (s *ProviderThrottleState) IsThrottled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.recoverLocked()
	return s.isThrottled
}

func (s *ProviderThrottleState) MarkThrottled() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.workers = min(ThrottledProviderWorkers, s.maxWorkers)
	s.isThrottled = true
	s.lastThrottled = time.Now()
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
}

// MarkRateLimited backs off workers to 1 and inserts a progressive
// provider-wide pause (RateLimitBasePause * 2^(streak-1), capped at
// RateLimitMaxPause, or retryAfter if larger).
func (s *ProviderThrottleState) MarkRateLimited(retryAfter time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.recoverLocked()

	now := time.Now()
	s.workers = min(ThrottledProviderWorkers, s.maxWorkers)
	s.isThrottled = true
	s.lastThrottled = now
	s.throttleStreak++

	shift := min(s.throttleStreak-1, 6)
	pause := RateLimitBasePause << shift
	if RateLimitMaxPause > 0 && pause > RateLimitMaxPause {
		pause = RateLimitMaxPause
	}
	if retryAfter > pause {
		pause = retryAfter
	}
	if pause > 0 {
		until := now.Add(pause)
		if until.After(s.pausedUntil) {
			s.pausedUntil = until
		}
		if until.After(s.nextRequest) {
			s.nextRequest = until
		}
	}

	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
	return pause
}

// PausedUntil returns the active provider-wide pause deadline, or zero if not paused.
func (s *ProviderThrottleState) PausedUntil() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pausedUntil.After(time.Now()) {
		return s.pausedUntil
	}
	return time.Time{}
}

// WaitIfPaused blocks until any active provider-wide pause expires or ctx is cancelled.
func (s *ProviderThrottleState) WaitIfPaused(ctx context.Context) error {
	for {
		s.mu.Lock()
		wait := time.Until(s.pausedUntil)
		s.mu.Unlock()

		if wait <= 0 {
			return nil
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// RecordDownloadComplete records a completed network download for this provider.
// On paced providers (requestDelay > 0), every PreemptivePauseEvery downloads in
// a continuous burst schedules a preemptive breather pause to avoid rolling-window 429s.
func (s *ProviderThrottleState) RecordDownloadComplete(requestDelay time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()

	now := time.Now()
	if !s.lastCompleted.IsZero() && now.Sub(s.lastCompleted) >= ThrottleCooldown {
		s.completedDownloads = 0
	}
	s.completedDownloads++
	s.lastCompleted = now

	if requestDelay > 0 && PreemptivePauseEvery > 0 && PreemptivePauseDuration > 0 && s.completedDownloads%PreemptivePauseEvery == 0 {
		until := now.Add(PreemptivePauseDuration)
		if until.After(s.pausedUntil) {
			s.pausedUntil = until
		}
		if until.After(s.nextRequest) {
			s.nextRequest = until
		}
		return PreemptivePauseDuration
	}
	return 0
}

func (s *ProviderThrottleState) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.workers = s.maxWorkers
	s.isThrottled = false
	s.throttleStreak = 0
	s.pausedUntil = time.Time{}
	s.nextRequest = time.Time{}
	s.completedDownloads = 0
	s.lastCompleted = time.Time{}
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
}

// AcquireWorker waits until a worker slot is available and increments the active count.
func (s *ProviderThrottleState) AcquireWorker(ctx context.Context) error {
	for {
		s.mu.Lock()
		s.initLocked()
		s.recoverLocked()
		if s.activeWorkers < s.workers {
			s.activeWorkers++
			s.mu.Unlock()
			return nil
		}
		notify := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-notify:
		}
	}
}

// WaitTurn enforces any active provider-wide pause and the minimum interval
// between consecutive requests for a provider. For paced providers (delay > 0),
// the interval progressively widens as a continuous download burst grows, and
// doubles while the provider is throttled.
func (s *ProviderThrottleState) WaitTurn(ctx context.Context, delay time.Duration) error {
	if err := s.WaitIfPaused(ctx); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}

	s.mu.Lock()
	s.initLocked()
	s.recoverLocked()

	now := time.Now()
	if !s.lastCompleted.IsZero() && now.Sub(s.lastCompleted) >= ThrottleCooldown {
		s.completedDownloads = 0
	}

	effective := delay
	if PreemptivePauseEvery > 0 && s.completedDownloads >= PreemptivePauseEvery {
		tiers := s.completedDownloads / PreemptivePauseEvery
		progressive := delay + (delay*time.Duration(tiers))/4
		if progressive > delay*2 {
			progressive = delay * 2
		}
		effective = progressive
	}
	if s.isThrottled && effective < delay*2 {
		effective = delay * 2
	}

	baseline := now
	if s.pausedUntil.After(baseline) {
		baseline = s.pausedUntil
	}
	if s.nextRequest.After(baseline) {
		baseline = s.nextRequest
	}
	wait := baseline.Sub(now)
	s.nextRequest = baseline.Add(effective)
	s.mu.Unlock()

	if wait <= 0 {
		return nil
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ReleaseWorker decrements the active worker count and signals waiting callers.
func (s *ProviderThrottleState) ReleaseWorker() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	if s.activeWorkers > 0 {
		s.activeWorkers--
	}
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
}

type providerSemaphore struct {
	sem *semaphore.Weighted
	cap int64
}

// Downloader manages polite scraping, page fetching, dynamic worker pools, and archive creation.
type Downloader struct {
	client         *http.Client
	mu             sync.Mutex
	semaphores     map[string]providerSemaphore
	throttleStates map[string]*ProviderThrottleState
}

// New creates a Downloader with per-provider worker management.
func New(client *http.Client) *Downloader {
	if client == nil {
		client = http.DefaultClient
	}
	return &Downloader{
		client:         client,
		semaphores:     make(map[string]providerSemaphore),
		throttleStates: make(map[string]*ProviderThrottleState),
	}
}

func providerMaxWorkers(prov provider.Provider) int {
	if prov != nil {
		if max := prov.Capabilities().MaxConcurrentDownloads; max > 0 {
			return max
		}
	}
	return DefaultProviderWorkers
}

// getSemaphore returns the concurrency semaphore for a specific provider ID.
func (d *Downloader) getSemaphore(providerID string, maxWorkers int) providerSemaphore {
	if maxWorkers <= 0 {
		maxWorkers = DefaultProviderWorkers
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	entry, exists := d.semaphores[providerID]
	if !exists {
		entry = providerSemaphore{
			sem: semaphore.NewWeighted(int64(maxWorkers)),
			cap: int64(maxWorkers),
		}
		d.semaphores[providerID] = entry
	}
	return entry
}

func (d *Downloader) providerThrottleState(providerID string, maxWorkers int) *ProviderThrottleState {
	if maxWorkers <= 0 {
		maxWorkers = DefaultProviderWorkers
	}
	d.mu.Lock()
	state, exists := d.throttleStates[providerID]
	if !exists {
		state = &ProviderThrottleState{
			maxWorkers: maxWorkers,
			workers:    maxWorkers,
		}
		d.throttleStates[providerID] = state
		d.mu.Unlock()
		return state
	}
	d.mu.Unlock()

	state.setMaxWorkers(maxWorkers)
	return state
}

// GetProviderThrottleState returns or initializes the concurrency state for a provider.
func (d *Downloader) GetProviderThrottleState(providerID string) *ProviderThrottleState {
	d.mu.Lock()
	defer d.mu.Unlock()

	state, exists := d.throttleStates[providerID]
	if !exists {
		state = &ProviderThrottleState{
			maxWorkers: DefaultProviderWorkers,
			workers:    DefaultProviderWorkers,
		}
		d.throttleStates[providerID] = state
	}
	return state
}

// ProviderWorkers returns the active worker count for a provider.
func (d *Downloader) ProviderWorkers(providerID string) int {
	return d.GetProviderThrottleState(providerID).Workers()
}

// ProviderWorkersFor returns the active worker count for a provider, applying
// any concurrency limit declared in its Capabilities.
func (d *Downloader) ProviderWorkersFor(prov provider.Provider) int {
	if prov == nil {
		return DefaultProviderWorkers
	}
	return d.providerThrottleState(prov.ID(), providerMaxWorkers(prov)).Workers()
}

// IsProviderThrottled returns true if the provider is currently backed off.
func (d *Downloader) IsProviderThrottled(providerID string) bool {
	return d.GetProviderThrottleState(providerID).IsThrottled()
}

// ResolveDestinationPath determines the target archive path for a chapter without downloading it.
// Text media (light novels) resolve to .md; everything else resolves to .cbz.
func ResolveDestinationPath(series domain.Series, chapter domain.Chapter, opts DownloadOptions) string {
	if opts.OutputFile != "" {
		return opts.OutputFile
	}

	ext := ".cbz"
	if opts.Media == domain.MediaText {
		ext = ".md"
	}

	sanitizedSeries := sanitizeFilename(series.Title)
	sanitizedChapter := sanitizeFilename(chapter.Title)
	if sanitizedChapter == "" {
		sanitizedChapter = fmt.Sprintf("Chapter_%d", chapter.Index)
	}
	filename := sanitizedChapter + ext
	if sanitizedSeries != "" {
		filename = sanitizedSeries + " - " + filename
	}

	if opts.SeriesDir != "" {
		return filepath.Join(opts.SeriesDir, filename)
	} else if opts.OutputDir != "" {
		base := filepath.Base(filepath.Clean(opts.OutputDir))
		cleanBase := strings.ToLower(strings.ReplaceAll(base, "_", " "))
		cleanSeries := strings.ToLower(strings.ReplaceAll(sanitizedSeries, "_", " "))
		if cleanBase == cleanSeries {
			return filepath.Join(opts.OutputDir, filename)
		}
		return filepath.Join(opts.OutputDir, sanitizedSeries, filename)
	}

	libDir := ResolveDefaultLibraryDir()
	if seriesDir := FindSeriesDirectoryInLibrary(libDir, series.Title); seriesDir != "" {
		return filepath.Join(seriesDir, filename)
	}

	return filepath.Join(libDir, sanitizedSeries, filename)
}

// countChapterPages reports how many pages a downloaded chapter contains. A
// prose chapter is a single Markdown file, so it counts as one page.
func countChapterPages(path string) int {
	if strings.EqualFold(filepath.Ext(path), ".md") {
		return 1
	}
	return countArchivePages(path)
}

func countArchivePages(cbzPath string) int {
	r, err := zip.OpenReader(cbzPath)
	if err != nil {
		return 0
	}
	defer func() { _ = r.Close() }()

	count := 0
	for _, f := range r.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".xml") && !f.FileInfo().IsDir() {
			count++
		}
	}
	return count
}

// DownloadChapter fetches all pages for a chapter and writes a .cbz archive.
// If the destination archive already exists and opts.Force is false, it skips downloading.
func (d *Downloader) DownloadChapter(
	ctx context.Context,
	prov provider.Provider,
	series domain.Series,
	chapter domain.Chapter,
	opts DownloadOptions,
) (*DownloadResult, error) {
	if prov == nil {
		return nil, fmt.Errorf("provider cannot be nil")
	}

	opts.Media = prov.Capabilities().Media

	// 1. Determine destination path and check for existing download
	destPath := ResolveDestinationPath(series, chapter, opts)
	absPath, err := filepath.Abs(destPath)
	if err != nil {
		absPath = destPath
	}

	targetDir := filepath.Dir(destPath)
	if opts.SeriesDir != "" {
		targetDir = opts.SeriesDir
	}

	if !opts.Force {
		if fi, err := os.Stat(destPath); err == nil && fi.Size() > 0 {
			absExisting, _ := filepath.Abs(destPath)
			return &DownloadResult{
				ProviderID:     prov.ID(),
				SeriesID:       series.ID,
				SeriesTitle:    series.Title,
				SeriesURL:      series.URL,
				SeriesFetchURL: series.URL,
				ChapterID:      chapter.ID,
				ChapterTitle:   chapter.Title,
				ChapterNumber:  chapter.Number,
				ChapterURL:     chapter.URL,
				FetchURL:       chapter.URL,
				FilePath:       absExisting,
				PageCount:      countChapterPages(destPath),
				Skipped:        true,
			}, nil
		}

		if existingFile := FindExistingChapterFile(targetDir, series, chapter, opts.Media); existingFile != "" {
			absExisting, _ := filepath.Abs(existingFile)
			return &DownloadResult{
				ProviderID:     prov.ID(),
				SeriesID:       series.ID,
				SeriesTitle:    series.Title,
				SeriesURL:      series.URL,
				SeriesFetchURL: series.URL,
				ChapterID:      chapter.ID,
				ChapterTitle:   chapter.Title,
				ChapterNumber:  chapter.Number,
				ChapterURL:     chapter.URL,
				FetchURL:       chapter.URL,
				FilePath:       absExisting,
				PageCount:      countChapterPages(existingFile),
				Skipped:        true,
			}, nil
		}
	}

	// 2. Acquire provider-level worker slot (up to the provider's cap, backing off to 1 if throttled)
	maxWorkers := providerMaxWorkers(prov)
	throttleState := d.providerThrottleState(prov.ID(), maxWorkers)
	semEntry := d.getSemaphore(prov.ID(), maxWorkers)

	weight := int64(1)
	if throttleState.IsThrottled() {
		weight = semEntry.cap
	}

	if err := semEntry.sem.Acquire(ctx, weight); err != nil {
		return nil, fmt.Errorf("acquiring worker slot for provider %s: %w", prov.ID(), err)
	}
	defer semEntry.sem.Release(weight)

	// 3. Prose media skips page discovery entirely: one HTTP fetch, one .md file.
	if opts.Media == domain.MediaText {
		return d.downloadTextChapter(ctx, prov, series, chapter, destPath, absPath, throttleState)
	}

	// 4. Discover chapter pages (respecting any active rate-limit pause and retrying 429s)
	var pages []domain.Page
	for attempt := 0; attempt < MaxRetries; attempt++ {
		if err := throttleState.WaitTurn(ctx, prov.Capabilities().RequestDelay); err != nil {
			return nil, fmt.Errorf("waiting for provider %s pacing: %w", prov.ID(), err)
		}
		pages, err = prov.GetPages(ctx, chapter)
		if err == nil {
			break
		}
		if isRateLimitError(err) {
			throttleState.MarkRateLimited(0)
			if attempt == MaxRetries-1 {
				return nil, fmt.Errorf("getting chapter pages: %w", err)
			}
			continue
		}
		if isThrottleError(err) {
			throttleState.MarkThrottled()
		}
		return nil, fmt.Errorf("getting chapter pages: %w", err)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("no pages found for chapter %s", chapter.ID)
	}

	// 5. Download page image bytes with a bounded per-provider worker pool
	pageDataList := make([]archive.PageData, len(pages))
	g, gctx := errgroup.WithContext(ctx)

	for i, p := range pages {
		idx := i
		page := p
		g.Go(func() error {
			if err := throttleState.AcquireWorker(gctx); err != nil {
				return err
			}
			defer throttleState.ReleaseWorker()

			data, err := d.fetchPageWithRetry(gctx, prov.ID(), page)
			if err != nil {
				return fmt.Errorf("page %d (%s): %w", page.Index, page.URL, err)
			}
			pageDataList[idx] = data
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, fmt.Errorf("downloading pages: %w", err)
	}

	// 6. Build .cbz archive
	if err := archive.WriteCBZ(destPath, series, chapter, pageDataList); err != nil {
		return nil, fmt.Errorf("writing CBZ: %w", err)
	}
	throttleState.RecordDownloadComplete(prov.Capabilities().RequestDelay)

	return &DownloadResult{
		ProviderID:     prov.ID(),
		SeriesID:       series.ID,
		SeriesTitle:    series.Title,
		SeriesURL:      series.URL,
		SeriesFetchURL: series.URL,
		ChapterID:      chapter.ID,
		ChapterTitle:   chapter.Title,
		ChapterNumber:  chapter.Number,
		ChapterURL:     chapter.URL,
		FetchURL:       chapter.URL,
		FilePath:       absPath,
		PageCount:      len(pageDataList),
	}, nil
}

// downloadTextChapter fetches a prose chapter and writes it as a .md file.
// It assumes the provider-level semaphore slot is already held by DownloadChapter.
func (d *Downloader) downloadTextChapter(
	ctx context.Context,
	prov provider.Provider,
	series domain.Series,
	chapter domain.Chapter,
	destPath string,
	absPath string,
	throttleState *ProviderThrottleState,
) (*DownloadResult, error) {
	textProv, ok := prov.(provider.TextProvider)
	if !ok {
		return nil, fmt.Errorf("provider %s declares text media but does not implement provider.TextProvider", prov.ID())
	}

	if err := throttleState.AcquireWorker(ctx); err != nil {
		return nil, fmt.Errorf("acquiring worker slot for provider %s: %w", prov.ID(), err)
	}
	defer throttleState.ReleaseWorker()

	delay := prov.Capabilities().RequestDelay
	var body string
	var err error
	for attempt := 0; attempt < MaxRetries; attempt++ {
		if err = throttleState.WaitTurn(ctx, delay); err != nil {
			return nil, fmt.Errorf("waiting for provider %s pacing: %w", prov.ID(), err)
		}

		body, err = textProv.GetChapterText(ctx, chapter)
		if err == nil {
			break
		}
		if isRateLimitError(err) {
			throttleState.MarkRateLimited(0)
			if attempt == MaxRetries-1 {
				return nil, fmt.Errorf("getting chapter text: %w", err)
			}
			continue
		}
		if !isThrottleError(err) {
			return nil, fmt.Errorf("getting chapter text: %w", err)
		}

		throttleState.MarkThrottled()
		if attempt == MaxRetries-1 {
			return nil, fmt.Errorf("getting chapter text: %w", err)
		}

		backoff := TextRetryBaseBackoff << attempt
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}

	if err := archive.WriteText(destPath, series, chapter, body); err != nil {
		return nil, fmt.Errorf("writing text chapter: %w", err)
	}
	throttleState.RecordDownloadComplete(delay)

	return &DownloadResult{
		ProviderID:     prov.ID(),
		SeriesID:       series.ID,
		SeriesTitle:    series.Title,
		SeriesURL:      series.URL,
		SeriesFetchURL: series.URL,
		ChapterID:      chapter.ID,
		ChapterTitle:   chapter.Title,
		ChapterNumber:  chapter.Number,
		ChapterURL:     chapter.URL,
		FetchURL:       chapter.URL,
		FilePath:       absPath,
		PageCount:      1,
	}, nil
}

// fetchPageWithRetry downloads a single image, dynamically backing off on rate limits.
func (d *Downloader) fetchPageWithRetry(ctx context.Context, providerID string, page domain.Page) (archive.PageData, error) {
	var lastErr error

	state := d.GetProviderThrottleState(providerID)
	for attempt := 0; attempt < MaxRetries; attempt++ {
		if err := state.WaitIfPaused(ctx); err != nil {
			return archive.PageData{}, err
		}
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return archive.PageData{}, ctx.Err()
			case <-time.After(time.Duration(attempt*250) * time.Millisecond):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, page.URL, nil)
		if err != nil {
			return archive.PageData{}, fmt.Errorf("creating page request: %w", err)
		}

		// Apply provider-supplied headers (e.g. Referer)
		for k, values := range page.Headers {
			for _, v := range values {
				req.Header.Add(k, v)
			}
		}

		resp, err := d.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		// HTTP 429 triggers an immediate progressive provider-wide pause across all workers.
		if resp.StatusCode == http.StatusTooManyRequests {
			retryHeader := resp.Header.Get("Retry-After")
			_ = resp.Body.Close()

			state.MarkRateLimited(parseRetryAfter(retryHeader))
			if err := state.WaitIfPaused(ctx); err != nil {
				return archive.PageData{}, err
			}
			lastErr = fmt.Errorf("throttled by provider (HTTP %d)", resp.StatusCode)
			continue
		}

		// Detect non-429 HTTP throttling (503 Service Unavailable, 403 Forbidden)
		if resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusForbidden {
			retryHeader := resp.Header.Get("Retry-After")
			_ = resp.Body.Close()

			// Back off this provider to 1 worker
			state.MarkThrottled()

			// Compute exponential backoff with Retry-After support
			backoff := time.Duration(1<<attempt) * 500 * time.Millisecond
			if ra := parseRetryAfter(retryHeader); ra > backoff {
				backoff = ra
			}
			if backoff > 10*time.Second {
				backoff = 10 * time.Second
			}

			select {
			case <-ctx.Done():
				return archive.PageData{}, ctx.Err()
			case <-time.After(backoff):
			}
			lastErr = fmt.Errorf("throttled by provider (HTTP %d)", resp.StatusCode)
			continue
		}

		if resp.StatusCode >= 500 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("server returned status: %s", resp.Status)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return archive.PageData{}, fmt.Errorf("unexpected status: %s", resp.Status)
		}

		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}

		ext := detectExtension(page.URL, data)
		return archive.PageData{
			Index:     page.Index,
			Extension: ext,
			Data:      data,
		}, nil
	}

	return archive.PageData{}, fmt.Errorf("failed after %d attempts: %w", MaxRetries, lastErr)
}

func detectExtension(rawURL string, data []byte) string {
	// 1. Sniff magic bytes
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return ".jpg"
	}
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return ".png"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return ".webp"
	}

	// 2. Fallback to URL extension
	ext := strings.ToLower(filepath.Ext(rawURL))
	if ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp" || ext == ".gif" {
		return ext
	}

	return ".jpg"
}

func sanitizeFilename(name string) string {
	replacer := strings.NewReplacer(
		": ", " - ",
		":", " - ",
		"/", "_",
		"//", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
	)
	clean := strings.TrimSpace(replacer.Replace(name))
	for strings.Contains(clean, "  ") {
		clean = strings.ReplaceAll(clean, "  ", " ")
	}
	// Avoid exceeding filesystem name length limits (max 255 bytes)
	if len(clean) > 200 {
		clean = strings.TrimSpace(clean[:200])
	}
	return clean
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "429")
}

func isThrottleError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "429") || strings.Contains(msg, "503") || strings.Contains(msg, "403")
}

func parseRetryAfter(header string) time.Duration {
	if header == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(strings.TrimSpace(header)); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}
	return 0
}
