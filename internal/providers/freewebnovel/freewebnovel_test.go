package freewebnovel_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/providers/freewebnovel"
)

const listHTML = `<!DOCTYPE html><html><body>
<a href="/genre/Action">Action</a>
<a href="/genre/Fantasy">Fantasy</a>
<a href="/genre/Action">Action</a>
<div class="ul-list1">
  <div class="li-row"><h3 class="tit"><a href="/novel/shadow-slave">Shadow Slave</a></h3></div>
  <div class="li-row"><h3 class="tit"><a href="/novel/re-zero">Re:Zero</a></h3></div>
</div>
</body></html>`

const seriesHTML = `<!DOCTYPE html><html><body>
<ul id="idData">
  <li><a href="/novel/shadow-slave/chapter-1" title="Chapter 1">Chapter 1</a></li>
</ul>
<script>window.chapterPagination = { totalPage: 10, pageSize: 40 };</script>
</body></html>`

const chapterHTML = `<!DOCTYPE html><html><body>
<div class="txt">
  <p>First line with <em>italics</em>.</p>
  <p>Second line.</p>
</div>
</body></html>`

func TestFreeWebNovel_EndToEnd(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/novel/shadow-slave" && r.URL.Query().Get("ajax") == "chapters" {
			page := r.URL.Query().Get("page")
			var html string
			if page == "1" {
				html = `<li><a href="/novel/shadow-slave/chapter-1" title="Chapter 1">Chapter 1</a></li><li><a href="/novel/shadow-slave/chapter-2" title="Chapter 2">Chapter 2</a></li>`
			} else {
				html = `<li><a href="/novel/shadow-slave/chapter-3" title="Chapter 3">Chapter 3</a></li>`
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"html": html})
			return
		}

		switch r.URL.Path {
		case "/", "/search", "/sort/most-popular", "/sort/latest-release/2", "/genre/Action/2":
			_, _ = w.Write([]byte(listHTML))
		case "/novel/shadow-slave":
			_, _ = w.Write([]byte(seriesHTML))
		case "/novel/shadow-slave/chapter-1":
			_, _ = w.Write([]byte(chapterHTML))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	p := freewebnovel.NewWithBaseURL(ts.URL, ts.Client())
	if !p.Capabilities().IsText() || p.Capabilities().MaxConcurrentDownloads != 1 || p.Capabilities().RequestDelay <= 0 {
		t.Fatalf("unexpected capabilities: %+v", p.Capabilities())
	}
	if !p.MatchesURL("https://freewebnovel.com/novel/shadow-slave") || p.MatchesURL("https://example.com") {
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
	if err != nil || len(chapters) != 3 {
		t.Fatalf("GetChapters = %+v, err=%v", chapters, err)
	}
	if chapters[0].Index != 0 || chapters[2].Index != 2 || chapters[2].Title != "Chapter 3" {
		t.Fatalf("unexpected chapter order: %+v", chapters)
	}

	if _, err := p.GetPages(context.Background(), chapters[0]); !errors.Is(err, freewebnovel.ErrTextOnly) {
		t.Fatalf("GetPages err = %v, want ErrTextOnly", err)
	}

	body, err := p.GetChapterText(context.Background(), chapters[0])
	if err != nil {
		t.Fatalf("GetChapterText failed: %v", err)
	}
	if !strings.Contains(body, "First line with *italics*.") || !strings.Contains(body, "Second line.") {
		t.Fatalf("unexpected chapter body: %q", body)
	}
}
