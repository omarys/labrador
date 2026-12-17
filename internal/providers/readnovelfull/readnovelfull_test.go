package readnovelfull_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/providers/readnovelfull"
)

const listHTML = `<!DOCTYPE html><html><body>
<ul class="dropdown-menu">
  <li><a href="/genres/Action">Action</a></li>
  <li><a href="/genres/Fantasy">Fantasy</a></li>
  <li><a href="/genres/Fantasy">Fantasy</a></li>
</ul>
<div class="list-novel">
  <div class="row"><h3 class="novel-title"><a href="/shadow-slave.html">Shadow Slave</a></h3></div>
  <div class="row"><h3 class="novel-title"><a href="/lord-of-the-mysteries.html">Lord of the Mysteries</a></h3></div>
</div>
</body></html>`

const seriesHTML = `<!DOCTYPE html><html><body>
<div id="rating" data-novel-id="1599"></div>
</body></html>`

const ajaxChaptersHTML = `<div class="panel-body"><ul class="list-chapter">
  <li><a href="/shadow-slave/chapter-1-nightmare-begins.html" title="Chapter 1 Nightmare Begins">Chapter 1 Nightmare Begins</a></li>
  <li><a href="/shadow-slave/chapter-2-the-first-nightmare.html" title="Chapter 2 The First Nightmare">Chapter 2 The First Nightmare</a></li>
</ul></div>`

const chapterHTML = `<!DOCTYPE html><html><body>
<div id="chr-content">
  <p>First paragraph with <em>emphasis</em>.</p>
  <p>Second paragraph.</p>
</div>
</body></html>`

func TestReadNovelFull_EndToEnd(t *testing.T) {
	var seenPaths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.RequestURI())
		switch r.URL.Path {
		case "/", "/novel-list/search", "/novel-list/most-popular-novel", "/novel-list/latest-release-novel", "/genres/Action":
			_, _ = w.Write([]byte(listHTML))
		case "/shadow-slave.html":
			_, _ = w.Write([]byte(seriesHTML))
		case "/ajax/chapter-archive":
			if r.URL.Query().Get("novelId") != "1599" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(ajaxChaptersHTML))
		case "/shadow-slave/chapter-1-nightmare-begins.html":
			_, _ = w.Write([]byte(chapterHTML))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	p := readnovelfull.NewWithBaseURL(ts.URL, ts.Client())
	if !p.Capabilities().IsText() || p.Capabilities().MaxConcurrentDownloads != 1 || p.Capabilities().RequestDelay <= 0 {
		t.Fatalf("unexpected capabilities: %+v", p.Capabilities())
	}
	if !p.MatchesURL("https://readnovelfull.com/shadow-slave.html") || p.MatchesURL("https://example.com/a") {
		t.Fatalf("MatchesURL mismatch")
	}

	tags, err := p.GetTags(context.Background())
	if err != nil || len(tags) != 2 || tags[0].ID != "Action" {
		t.Fatalf("GetTags = %+v, err=%v", tags, err)
	}

	results, err := p.Search(context.Background(), "shadow slave")
	if err != nil || len(results) != 2 || results[0].ID != "shadow-slave" {
		t.Fatalf("Search = %+v, err=%v", results, err)
	}

	browsed, err := p.Browse(context.Background(), provider.BrowseOptions{Tag: &domain.Tag{ID: "Action"}, Page: 2})
	if err != nil || len(browsed) != 2 {
		t.Fatalf("Browse = %+v, err=%v", browsed, err)
	}

	chapters, err := p.GetChapters(context.Background(), results[0])
	if err != nil || len(chapters) != 2 {
		t.Fatalf("GetChapters = %+v, err=%v", chapters, err)
	}
	if chapters[0].Number == nil || *chapters[0].Number != 1 || chapters[1].Index != 1 {
		t.Fatalf("unexpected chapters: %+v", chapters)
	}

	if _, err := p.GetPages(context.Background(), chapters[0]); !errors.Is(err, readnovelfull.ErrTextOnly) {
		t.Fatalf("GetPages err = %v, want ErrTextOnly", err)
	}

	body, err := p.GetChapterText(context.Background(), chapters[0])
	if err != nil {
		t.Fatalf("GetChapterText failed: %v", err)
	}
	if !strings.Contains(body, "First paragraph with *emphasis*.") || !strings.Contains(body, "Second paragraph.") {
		t.Fatalf("unexpected chapter body: %q", body)
	}
}
