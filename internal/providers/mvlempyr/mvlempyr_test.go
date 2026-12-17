package mvlempyr_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/providers/mvlempyr"
)

const catalogJSON = `[
  {"name":"Shadow Slave","slug":"shadow-slave","associated-names":"","genre":["Action","Fantasy"]},
  {"name":"Lord of the Mysteries","slug":"lord-of-the-mysteries","associated-names":"LOTM","genre":["Fantasy","Mystery"]}
]`

const novelHTML = `<!DOCTYPE html><html><body>
<div id="novel-code">10</div>
</body></html>`

// 7^10 mod 1999999997 = 282475249
const postsJSON = `[
  {"acf":{"chapter_number":2,"ch_name":"Chapter 2: Second"}},
  {"acf":{"chapter_number":"1","ch_name":"Chapter 1: First"}}
]`

const chapterHTML = `<!DOCTYPE html><html><body>
<div id="chapter">
  <p>Opening paragraph with <strong>bold</strong>.</p>
  <p>Second paragraph.</p>
</div>
</body></html>`

func TestMVLEMPYR_EndToEnd(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wp-json/wp/v2/mvl-novels":
			_, _ = w.Write([]byte(catalogJSON))
		case "/novel/shadow-slave":
			_, _ = w.Write([]byte(novelHTML))
		case "/wp-json/wp/v2/posts":
			if r.URL.Query().Get("tags") != "282475249" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(postsJSON))
		case "/chapter/10-1":
			_, _ = w.Write([]byte(chapterHTML))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	p := mvlempyr.NewWithBaseURLs(ts.URL, ts.URL, ts.Client())
	if !p.Capabilities().IsText() || p.Capabilities().MaxConcurrentDownloads != 1 || p.Capabilities().RequestDelay <= 0 {
		t.Fatalf("unexpected capabilities: %+v", p.Capabilities())
	}
	if !p.MatchesURL("https://www.mvlempyr.com/novel/shadow-slave") || !p.MatchesURL("https://www.mvlempyr.io/novel/x") || p.MatchesURL("https://example.com") {
		t.Fatalf("MatchesURL mismatch")
	}

	tags, err := p.GetTags(context.Background())
	if err != nil || len(tags) != 3 || tags[0].ID != "action" {
		t.Fatalf("GetTags = %+v, err=%v", tags, err)
	}

	results, err := p.Search(context.Background(), "shadow")
	if err != nil || len(results) != 1 || results[0].ID != "shadow-slave" {
		t.Fatalf("Search = %+v, err=%v", results, err)
	}

	browsed, err := p.Browse(context.Background(), provider.BrowseOptions{Tag: &domain.Tag{ID: "mystery"}})
	if err != nil || len(browsed) != 1 || browsed[0].ID != "lord-of-the-mysteries" {
		t.Fatalf("Browse = %+v, err=%v", browsed, err)
	}

	chapters, err := p.GetChapters(context.Background(), results[0])
	if err != nil || len(chapters) != 2 {
		t.Fatalf("GetChapters = %+v, err=%v", chapters, err)
	}
	if chapters[0].Title != "Chapter 1: First" || chapters[0].Index != 0 || chapters[1].Title != "Chapter 2: Second" {
		t.Fatalf("chapters not sorted ascending: %+v", chapters)
	}

	if _, err := p.GetPages(context.Background(), chapters[0]); !errors.Is(err, mvlempyr.ErrTextOnly) {
		t.Fatalf("GetPages err = %v, want ErrTextOnly", err)
	}

	body, err := p.GetChapterText(context.Background(), chapters[0])
	if err != nil {
		t.Fatalf("GetChapterText failed: %v", err)
	}
	if !strings.Contains(body, "Opening paragraph with **bold**.") || !strings.Contains(body, "Second paragraph.") {
		t.Fatalf("unexpected chapter body: %q", body)
	}
}
