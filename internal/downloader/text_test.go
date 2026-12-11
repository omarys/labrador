package downloader_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
)

// textProv is a prose provider: it declares text media and implements
// provider.TextProvider instead of returning page images.
type textProv struct {
	id            string
	body          string
	err           error
	maxConcurrent int
	requestDelay  time.Duration
	delay         time.Duration
	failFirst     int32
	failErr       error
	calls         int32
	active        int32
	peak          int32
}

func (p *textProv) ID() string   { return p.id }
func (p *textProv) Name() string { return p.id }

func (p *textProv) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		Media:                  domain.MediaText,
		MaxConcurrentDownloads: p.maxConcurrent,
		RequestDelay:           p.requestDelay,
	}
}

func (p *textProv) MatchesURL(string) bool { return true }

func (p *textProv) Search(context.Context, string) ([]domain.Series, error) { return nil, nil }

func (p *textProv) Browse(context.Context, provider.BrowseOptions) ([]domain.Series, error) {
	return nil, nil
}

func (p *textProv) GetTags(context.Context) ([]domain.Tag, error) { return nil, nil }

func (p *textProv) GetChapters(context.Context, domain.Series) ([]domain.Chapter, error) {
	return nil, nil
}

func (p *textProv) GetPages(context.Context, domain.Chapter) ([]domain.Page, error) {
	return nil, os.ErrInvalid // must never be called for text media
}

func (p *textProv) GetChapterText(context.Context, domain.Chapter) (string, error) {
	call := atomic.AddInt32(&p.calls, 1)
	cur := atomic.AddInt32(&p.active, 1)
	for {
		peak := atomic.LoadInt32(&p.peak)
		if cur <= peak || atomic.CompareAndSwapInt32(&p.peak, peak, cur) {
			break
		}
	}
	if p.delay > 0 {
		time.Sleep(p.delay)
	}
	atomic.AddInt32(&p.active, -1)
	if p.failFirst > 0 && call <= p.failFirst {
		return "", p.failErr
	}
	return p.body, p.err
}

func TestDownloadChapter_TextMedia_WritesMarkdown(t *testing.T) {
	outDir := t.TempDir()
	prov := &textProv{id: "novel", body: "Paragraph one.\n\n\nParagraph two.\n"}
	dl := downloader.New(nil)

	series := domain.Series{ID: "s1", Title: "Some Series", URL: "https://example.com/book/some-series"}
	chapter := domain.Chapter{ID: "c1", Title: "Chapter 12", URL: series.URL + "/chapter-12"}

	res, err := dl.DownloadChapter(context.Background(), prov, series, chapter, downloader.DownloadOptions{OutputDir: outDir})
	if err != nil {
		t.Fatalf("DownloadChapter failed: %v", err)
	}

	wantPath := filepath.Join(outDir, "Some Series", "Some Series - Chapter 12.md")
	if res.FilePath != wantPath {
		t.Errorf("FilePath = %q, want %q", res.FilePath, wantPath)
	}
	if res.PageCount != 1 {
		t.Errorf("PageCount = %d, want 1", res.PageCount)
	}
	if res.Skipped {
		t.Errorf("first download should not be skipped")
	}

	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("reading chapter file: %v", err)
	}
	want := "# Chapter 12\n\nParagraph one.\n\nParagraph two.\n"
	if string(data) != want {
		t.Fatalf("unexpected contents:\n got %q\nwant %q", string(data), want)
	}
}

func TestDownloadChapter_TextMedia_SkipsExisting(t *testing.T) {
	outDir := t.TempDir()
	prov := &textProv{id: "novel", body: "Body."}
	dl := downloader.New(nil)

	series := domain.Series{ID: "s1", Title: "Some Series"}
	chapter := domain.Chapter{ID: "c1", Title: "Chapter 12"}

	if _, err := dl.DownloadChapter(context.Background(), prov, series, chapter, downloader.DownloadOptions{OutputDir: outDir}); err != nil {
		t.Fatalf("first download failed: %v", err)
	}

	res, err := dl.DownloadChapter(context.Background(), prov, series, chapter, downloader.DownloadOptions{OutputDir: outDir})
	if err != nil {
		t.Fatalf("second download failed: %v", err)
	}
	if !res.Skipped {
		t.Errorf("second download should be skipped")
	}
	if res.PageCount != 1 {
		t.Errorf("PageCount = %d, want 1", res.PageCount)
	}
}

func TestResolveDestinationPath_TextMedia(t *testing.T) {
	series := domain.Series{Title: "Some Series"}
	chapter := domain.Chapter{Title: "Chapter 12"}

	got := downloader.ResolveDestinationPath(series, chapter, downloader.DownloadOptions{
		OutputDir: "/tmp/lib",
		Media:     domain.MediaText,
	})
	want := filepath.Join("/tmp/lib", "Some Series", "Some Series - Chapter 12.md")
	if got != want {
		t.Errorf("ResolveDestinationPath = %q, want %q", got, want)
	}

	got = downloader.ResolveDestinationPath(series, chapter, downloader.DownloadOptions{OutputDir: "/tmp/lib"})
	want = filepath.Join("/tmp/lib", "Some Series", "Some Series - Chapter 12.cbz")
	if got != want {
		t.Errorf("image media path = %q, want %q", got, want)
	}
}

func TestFindExistingChapterFile_TextMedia(t *testing.T) {
	dir := t.TempDir()
	series := domain.Series{ID: "s1", Title: "Some Series"}
	chapter := domain.Chapter{ID: "c1", Title: "Chapter 12"}

	target := filepath.Join(dir, "Some Series - Chapter 12.md")
	if err := os.WriteFile(target, []byte("# Chapter 12\n\nBody.\n"), 0o644); err != nil {
		t.Fatalf("writing existing chapter file: %v", err)
	}

	if got := downloader.FindExistingChapterFile(dir, series, chapter, domain.MediaText); got != target {
		t.Errorf("FindExistingChapterFile = %q, want %q", got, target)
	}
}

// TestChapterLookupIgnoresTheOtherMediaType is the same-title coexistence rule: a
// comic archive numbered 12 does not mean prose chapter 12 is downloaded, and a
// prose chapter does not satisfy an image chapter. Without this a manhwa and a
// light novel sharing a title (and therefore a library directory) would shadow
// each other's chapters.
func TestChapterLookupIgnoresTheOtherMediaType(t *testing.T) {
	dir := t.TempDir()
	series := domain.Series{ID: "s1", Title: "Shadow Slave"}
	chapter := domain.Chapter{ID: "c1", Title: "Chapter 12"}

	archive := filepath.Join(dir, "Shadow Slave - Chapter 12.cbz")
	if err := os.WriteFile(archive, []byte("PK\x03\x04archive"), 0o644); err != nil {
		t.Fatalf("writing archive: %v", err)
	}

	if got := downloader.FindExistingChapterFile(dir, series, chapter, domain.MediaText); got != "" {
		t.Errorf("text lookup found %q, want nothing: only .md counts for prose", got)
	}
	if got := downloader.FindExistingChapterFile(dir, series, chapter, domain.MediaImage); got != archive {
		t.Errorf("image lookup = %q, want %q", got, archive)
	}

	prose := filepath.Join(dir, "Shadow Slave - Chapter 12.md")
	if err := os.WriteFile(prose, []byte("# Chapter 12\n\nBody.\n"), 0o644); err != nil {
		t.Fatalf("writing prose: %v", err)
	}

	if got := downloader.FindExistingChapterFile(dir, series, chapter, domain.MediaText); got != prose {
		t.Errorf("text lookup = %q, want %q", got, prose)
	}
	if got := downloader.FindExistingChapterFile(dir, series, chapter, domain.MediaImage); got != archive {
		t.Errorf("image lookup = %q, want the archive %q, not the prose file", got, archive)
	}
}

func TestDownloadChapter_MaxConcurrentDownloads_One(t *testing.T) {
	origCooldown := downloader.ThrottleCooldown
	downloader.ThrottleCooldown = 30 * time.Millisecond
	defer func() { downloader.ThrottleCooldown = origCooldown }()

	outDir := t.TempDir()
	prov := &textProv{
		id:            "serial-novel",
		body:          "Chapter text.",
		maxConcurrent: 1,
		delay:         40 * time.Millisecond,
	}
	dl := downloader.New(nil)

	if w := dl.ProviderWorkersFor(prov); w != 1 {
		t.Fatalf("ProviderWorkersFor before download = %d, want 1", w)
	}

	series := domain.Series{ID: "s1", Title: "Serial Novel"}
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 1; i <= 3; i++ {
		wg.Add(1)
		ch := domain.Chapter{ID: fmt.Sprintf("c%d", i), Title: fmt.Sprintf("Chapter %d", i)}
		go func(chapter domain.Chapter) {
			defer wg.Done()
			_, err := dl.DownloadChapter(context.Background(), prov, series, chapter, downloader.DownloadOptions{OutputDir: outDir})
			errs <- err
		}(ch)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("DownloadChapter failed: %v", err)
		}
	}
	if peak := atomic.LoadInt32(&prov.peak); peak != 1 {
		t.Fatalf("peak concurrent downloads = %d, want 1", peak)
	}

	// Throttle recovery must not raise the limit above the provider's declared cap.
	dl.GetProviderThrottleState(prov.ID()).MarkThrottled()
	time.Sleep(45 * time.Millisecond)
	if w := dl.ProviderWorkersFor(prov); w != 1 {
		t.Fatalf("ProviderWorkersFor after cooldown = %d, want 1", w)
	}
	if w := dl.ProviderWorkers(prov.ID()); w != 1 {
		t.Fatalf("ProviderWorkers after cooldown = %d, want 1", w)
	}
}

func TestDownloadChapter_TextMedia_RequestDelayPacing(t *testing.T) {
	outDir := t.TempDir()
	prov := &textProv{
		id:            "paced-novel",
		body:          "Chapter text.",
		maxConcurrent: 1,
		requestDelay:  50 * time.Millisecond,
	}
	dl := downloader.New(nil)
	series := domain.Series{ID: "s1", Title: "Paced Novel"}

	start := time.Now()
	for i := 1; i <= 3; i++ {
		ch := domain.Chapter{ID: fmt.Sprintf("c%d", i), Title: fmt.Sprintf("Chapter %d", i)}
		if _, err := dl.DownloadChapter(context.Background(), prov, series, ch, downloader.DownloadOptions{OutputDir: outDir}); err != nil {
			t.Fatalf("DownloadChapter %d failed: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	// 3 requests require at least 2 inter-request intervals (2 * 50ms = 100ms).
	if elapsed < 90*time.Millisecond {
		t.Fatalf("3 paced downloads finished in %v, want at least ~100ms", elapsed)
	}
}

func TestDownloadChapter_TextMedia_RetriesOn429(t *testing.T) {
	origPause := downloader.RateLimitBasePause
	origMaxPause := downloader.RateLimitMaxPause
	downloader.RateLimitBasePause = 15 * time.Millisecond
	downloader.RateLimitMaxPause = 60 * time.Millisecond
	defer func() {
		downloader.RateLimitBasePause = origPause
		downloader.RateLimitMaxPause = origMaxPause
	}()

	outDir := t.TempDir()
	prov := &textProv{
		id:            "throttled-novel",
		body:          "Recovered prose.",
		maxConcurrent: 1,
		requestDelay:  10 * time.Millisecond,
		failFirst:     2,
		failErr:       fmt.Errorf("unexpected status: 429 Too Many Requests"),
	}
	dl := downloader.New(nil)
	series := domain.Series{ID: "s1", Title: "Throttled Novel"}
	ch := domain.Chapter{ID: "c1", Title: "Chapter 1"}

	start := time.Now()
	res, err := dl.DownloadChapter(context.Background(), prov, series, ch, downloader.DownloadOptions{OutputDir: outDir})
	if err != nil {
		t.Fatalf("DownloadChapter should recover after 429 retries, got: %v", err)
	}
	// First 429 pauses 15ms, second consecutive 429 pauses 30ms => >= 45ms total.
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("expected progressive 429 pauses (>= ~45ms), finished in %v", elapsed)
	}
	if calls := atomic.LoadInt32(&prov.calls); calls != 3 {
		t.Fatalf("GetChapterText called %d times, want 3", calls)
	}
	if !dl.IsProviderThrottled(prov.ID()) {
		t.Fatalf("expected provider to be marked throttled after 429")
	}
	if res.PageCount != 1 {
		t.Fatalf("PageCount = %d, want 1", res.PageCount)
	}
}

func TestProviderThrottleState_MarkRateLimited_ProgressiveAndRetryAfter(t *testing.T) {
	origBase := downloader.RateLimitBasePause
	origMax := downloader.RateLimitMaxPause
	origCooldown := downloader.ThrottleCooldown
	downloader.RateLimitBasePause = 20 * time.Millisecond
	downloader.RateLimitMaxPause = 50 * time.Millisecond
	downloader.ThrottleCooldown = 100 * time.Millisecond
	defer func() {
		downloader.RateLimitBasePause = origBase
		downloader.RateLimitMaxPause = origMax
		downloader.ThrottleCooldown = origCooldown
	}()

	dl := downloader.New(nil)
	state := dl.GetProviderThrottleState("any-provider")

	if p1 := state.MarkRateLimited(0); p1 != 20*time.Millisecond {
		t.Fatalf("1st 429 pause = %v, want 20ms", p1)
	}
	if p2 := state.MarkRateLimited(0); p2 != 40*time.Millisecond {
		t.Fatalf("2nd 429 pause = %v, want 40ms", p2)
	}
	if p3 := state.MarkRateLimited(0); p3 != 50*time.Millisecond {
		t.Fatalf("3rd 429 pause = %v, want capped 50ms", p3)
	}
	if p4 := state.MarkRateLimited(80 * time.Millisecond); p4 != 80*time.Millisecond {
		t.Fatalf("Retry-After override pause = %v, want 80ms", p4)
	}
	if state.PausedUntil().IsZero() {
		t.Fatalf("expected PausedUntil to be set")
	}
}

func TestDownloadChapter_TextMedia_PreemptivePauseAfterBurst(t *testing.T) {
	origEvery := downloader.PreemptivePauseEvery
	origDur := downloader.PreemptivePauseDuration
	downloader.PreemptivePauseEvery = 2
	downloader.PreemptivePauseDuration = 60 * time.Millisecond
	defer func() {
		downloader.PreemptivePauseEvery = origEvery
		downloader.PreemptivePauseDuration = origDur
	}()

	outDir := t.TempDir()
	prov := &textProv{
		id:            "burst-novel",
		body:          "Chapter text.",
		maxConcurrent: 1,
		requestDelay:  15 * time.Millisecond,
	}
	dl := downloader.New(nil)
	series := domain.Series{ID: "s1", Title: "Burst Novel"}

	start := time.Now()
	for i := 1; i <= 3; i++ {
		ch := domain.Chapter{ID: fmt.Sprintf("c%d", i), Title: fmt.Sprintf("Chapter %d", i)}
		if _, err := dl.DownloadChapter(context.Background(), prov, series, ch, downloader.DownloadOptions{OutputDir: outDir}); err != nil {
			t.Fatalf("DownloadChapter %d failed: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	// Ch1->Ch2 waits ~15ms, Ch2 triggers 60ms preemptive breather before Ch3 => >= ~75ms.
	if elapsed < 65*time.Millisecond {
		t.Fatalf("expected preemptive breather pause after burst, finished in %v", elapsed)
	}
}
