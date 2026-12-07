package xoxocomic_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/providers/xoxocomic"
)

const searchHTML = `<!DOCTYPE html><html><body>
<div class="items">
  <div class="item">
    <div class="image"><a href="/comic/batman-robin-eternal"><img class="lazy" src="data:image/png;base64,R0lGOD==" data-original="/images/series/309.jpg" /></a></div>
    <figcaption><h3><a class="jtip" href="/comic/batman-robin-eternal">Batman &amp; Robin Eternal</a></h3></figcaption>
  </div>
  <div class="item">
    <div class="image"><a href="/comic/wolverine-2024"><img src="/images/series/412.jpg" /></a></div>
    <figcaption><h3><a class="jtip" href="/comic/wolverine-2024">Wolverine (2024)</a></h3></figcaption>
  </div>
  <div class="item">
    <figcaption><h3><a class="jtip" href="/comic/wolverine-2024">Wolverine (2024)</a></h3></figcaption>
  </div>
</div>
</body></html>`

const genresHTML = `<!DOCTYPE html><html><body>
<ul class="dropdown-menu megamenu">
  <li><a href="https://xoxocomic.com/marvel-comic">Marvel</a></li>
  <li><a href="https://xoxocomic.com/dc-comics-comic">DC Comics</a></li>
  <li><a href="/action-comic">Action</a></li>
  <li><a href="/action-comic">Action</a></li>
  <li><a href="/comic/not-a-genre">Ignored Nested</a></li>
</ul>
</body></html>`

const chaptersPage1HTML = `<!DOCTYPE html><html><body>
<div id="nt_listchapter">
  <ul>
    <li class="row"><div class="chapter"><a href="/comic/wolverine-2024/issue-30">Wolverine (2024) Issue #30</a></div></li>
    <li class="row"><div class="chapter"><a href="/comic/wolverine-2024/issue-29">Wolverine (2024) Issue #29</a></div></li>
  </ul>
  <ul class="pagination">
    <li><a href="wolverine-2024?page=2">2</a></li>
    <li><a href="wolverine-2024?page=2">»</a></li>
  </ul>
</div>
</body></html>`

const chaptersPage2HTML = `<!DOCTYPE html><html><body>
<div id="nt_listchapter">
  <ul>
    <li class="row"><div class="chapter"><a href="/comic/wolverine-2024/issue-2">Wolverine (2024) Issue #2</a></div></li>
    <li class="row"><div class="chapter"><a href="/comic/wolverine-2024/issue-1">Wolverine (2024) Issue #1</a></div></li>
  </ul>
</div>
</body></html>`

const readerHTML = `<!DOCTYPE html><html><body>
<div class="reading-detail">
  <div class="page-chapter"><img class="lazy" src="data:image/png;base64,R0lGOD==" data-original="/comic/wolverine-2024/issue-1/293736/1.jpg" /></div>
  <div class="page-chapter"><img class="lazy" src="data:image/png;base64,R0lGOD==" data-original="/comic/wolverine-2024/issue-1/293736/2.jpg" /></div>
  <div class="page-chapter"><img class="lazy" src="data:image/png;base64,R0lGOD==" data-src="/comic/wolverine-2024/issue-1/293736/3.jpg" /></div>
</div>
</body></html>`

func TestMetadataAndMatchesURL(t *testing.T) {
	p := xoxocomic.New(nil)
	if p.ID() != "xoxocomic" {
		t.Fatalf("ID() = %q, want xoxocomic", p.ID())
	}
	if p.Name() != "XoxoComic" {
		t.Fatalf("Name() = %q, want XoxoComic", p.Name())
	}

	caps := p.Capabilities()
	if !caps.CanSearch || !caps.CanBrowse || !caps.HasTags {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if caps.IsText() {
		t.Fatalf("xoxocomic should be image media, not text")
	}

	matchTests := []struct {
		url  string
		want bool
	}{
		{"https://xoxocomic.com/comic/wolverine-2024", true},
		{"https://www.xoxocomic.com/comic/wolverine-2024/issue-1", true},
		{"https://notxoxocomic.com/comic/wolverine-2024", false},
		{"https://readcomicsonline.lol/comic/batman", false},
	}
	for _, tt := range matchTests {
		if got := p.MatchesURL(tt.url); got != tt.want {
			t.Errorf("MatchesURL(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}

func TestSearch(t *testing.T) {
	var gotPath, gotKeyword string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKeyword = r.URL.Query().Get("keyword")
		_, _ = w.Write([]byte(searchHTML))
	}))
	defer ts.Close()

	p := xoxocomic.NewWithBaseURL(ts.URL, ts.Client())
	series, err := p.Search(context.Background(), "batman")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if gotPath != "/search-comic" || gotKeyword != "batman" {
		t.Fatalf("Search requested path=%q keyword=%q, want /search-comic and batman", gotPath, gotKeyword)
	}
	if len(series) != 2 {
		t.Fatalf("got %d series, want 2: %+v", len(series), series)
	}
	if series[0].ID != "batman-robin-eternal" || series[0].Title != "Batman & Robin Eternal" || series[0].URL != ts.URL+"/comic/batman-robin-eternal" {
		t.Errorf("series[0] = %+v", series[0])
	}
	if series[1].ID != "wolverine-2024" || series[1].Title != "Wolverine (2024)" || series[1].URL != ts.URL+"/comic/wolverine-2024" {
		t.Errorf("series[1] = %+v", series[1])
	}
}

func TestBrowse(t *testing.T) {
	tests := []struct {
		name      string
		opts      provider.BrowseOptions
		wantPath  string
		wantQuery string
	}{
		{
			name:      "default popular page 1",
			opts:      provider.BrowseOptions{},
			wantPath:  "/popular-comic",
			wantQuery: "",
		},
		{
			name:      "recent page 2",
			opts:      provider.BrowseOptions{Sort: domain.SortRecent, Page: 2},
			wantPath:  "/new-comic",
			wantQuery: "page=2",
		},
		{
			name:      "tag browse page 3",
			opts:      provider.BrowseOptions{Tag: &domain.Tag{ID: "action-comic", Label: "Action"}, Page: 3},
			wantPath:  "/action-comic",
			wantQuery: "page=3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath, gotQuery string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotQuery = r.URL.RawQuery
				_, _ = w.Write([]byte(searchHTML))
			}))
			defer ts.Close()

			p := xoxocomic.NewWithBaseURL(ts.URL, ts.Client())
			series, err := p.Browse(context.Background(), tt.opts)
			if err != nil {
				t.Fatalf("Browse failed: %v", err)
			}
			if gotPath != tt.wantPath || gotQuery != tt.wantQuery {
				t.Fatalf("Browse requested %s?%s, want %s?%s", gotPath, gotQuery, tt.wantPath, tt.wantQuery)
			}
			if len(series) != 2 {
				t.Fatalf("got %d series, want 2", len(series))
			}
		})
	}
}

func TestGetTags(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/genres" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(genresHTML))
	}))
	defer ts.Close()

	p := xoxocomic.NewWithBaseURL(ts.URL, ts.Client())
	tags, err := p.GetTags(context.Background())
	if err != nil {
		t.Fatalf("GetTags failed: %v", err)
	}
	want := []domain.Tag{
		{ID: "marvel-comic", Label: "Marvel"},
		{ID: "dc-comics-comic", Label: "DC Comics"},
		{ID: "action-comic", Label: "Action"},
	}
	if len(tags) != len(want) {
		t.Fatalf("got %d tags %+v, want %+v", len(tags), tags, want)
	}
	for i := range want {
		if tags[i] != want[i] {
			t.Errorf("tag[%d] = %+v, want %+v", i, tags[i], want[i])
		}
	}
}

func TestGetTagsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ts.Close()

	p := xoxocomic.NewWithBaseURL(ts.URL, ts.Client())
	tags, err := p.GetTags(context.Background())
	if err == nil {
		t.Fatalf("expected error, got tags: %+v", tags)
	}
	if len(tags) != 0 {
		t.Fatalf("expected empty tags on error, got %+v", tags)
	}
}

func TestGetChaptersPaginationAndOrdering(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(chaptersPage2HTML))
			return
		}
		_, _ = w.Write([]byte(chaptersPage1HTML))
	}))
	defer ts.Close()

	p := xoxocomic.NewWithBaseURL(ts.URL, ts.Client())
	series := domain.Series{
		ID:    "wolverine-2024",
		Title: "Wolverine (2024)",
		URL:   ts.URL + "/comic/wolverine-2024",
	}

	chapters, err := p.GetChapters(context.Background(), series)
	if err != nil {
		t.Fatalf("GetChapters failed: %v", err)
	}
	if len(chapters) != 4 {
		t.Fatalf("got %d chapters, want 4: %+v", len(chapters), chapters)
	}

	wantNums := []float64{1, 2, 29, 30}
	for i, wantNum := range wantNums {
		ch := chapters[i]
		if ch.Index != i {
			t.Errorf("chapter[%d].Index = %d, want %d", i, ch.Index, i)
		}
		if ch.Number == nil || *ch.Number != wantNum {
			t.Errorf("chapter[%d].Number = %v, want %v (title=%q)", i, ch.Number, wantNum, ch.Title)
		}
	}
}

func TestGetPages(t *testing.T) {
	var requestedPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath = r.URL.Path
		_, _ = w.Write([]byte(readerHTML))
	}))
	defer ts.Close()

	p := xoxocomic.NewWithBaseURL(ts.URL, ts.Client())
	chapter := domain.Chapter{
		ID:  "issue-1",
		URL: ts.URL + "/comic/wolverine-2024/issue-1",
	}

	pages, err := p.GetPages(context.Background(), chapter)
	if err != nil {
		t.Fatalf("GetPages failed: %v", err)
	}
	if requestedPath != "/comic/wolverine-2024/issue-1/all" {
		t.Fatalf("GetPages requested %q, want /comic/wolverine-2024/issue-1/all", requestedPath)
	}
	if len(pages) != 3 {
		t.Fatalf("got %d pages, want 3: %+v", len(pages), pages)
	}
	wantAllURL := ts.URL + "/comic/wolverine-2024/issue-1/all"
	for i, pg := range pages {
		if pg.Index != i {
			t.Errorf("page[%d].Index = %d, want %d", i, pg.Index, i)
		}
		if gotRef := http.Header(pg.Headers).Get("Referer"); gotRef != wantAllURL {
			t.Errorf("page[%d] Referer = %q, want %q", i, gotRef, wantAllURL)
		}
	}
	if pages[0].URL != ts.URL+"/comic/wolverine-2024/issue-1/293736/1.jpg" {
		t.Errorf("page[0].URL = %q", pages[0].URL)
	}
	if pages[2].URL != ts.URL+"/comic/wolverine-2024/issue-1/293736/3.jpg" {
		t.Errorf("page[2].URL = %q", pages[2].URL)
	}
}
