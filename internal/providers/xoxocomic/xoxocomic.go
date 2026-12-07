package xoxocomic

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/provider"
)

const (
	ID             = "xoxocomic"
	Name           = "XoxoComic"
	DefaultBaseURL = "https://xoxocomic.com"

	maxChapterPages = 100
)

var (
	reIssueTitle = regexp.MustCompile(`(?i)\b(?:issue|chapter|ch|#)\s*#?\s*([0-9]+(?:\.[0-9]+)?)`)
	reIssueSlug  = regexp.MustCompile(`(?i)/(?:issue|chapter)-([0-9]+(?:\.[0-9]+)?)(?:/|$)`)
)

// Provider implements provider.Provider for xoxocomic.com.
type Provider struct {
	baseURL string
	client  *http.Client
}

// New creates a XoxoComic provider using DefaultBaseURL.
func New(client *http.Client) *Provider {
	return NewWithBaseURL(DefaultBaseURL, client)
}

// NewWithBaseURL creates a XoxoComic provider targeting a custom base URL (e.g. for tests).
func NewWithBaseURL(baseURL string, client *http.Client) *Provider {
	if client == nil {
		client = http.DefaultClient
	}
	return &Provider{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
	}
}

func (p *Provider) ID() string { return ID }

func (p *Provider) Name() string { return Name }

func (p *Provider) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		CanSearch: true,
		CanBrowse: true,
		SupportedSorts: []domain.SortOrder{
			domain.SortPopular,
			domain.SortRecent,
		},
		HasTags: true,
	}
}

func (p *Provider) MatchesURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "xoxocomic.com" || strings.HasSuffix(host, ".xoxocomic.com")
}

func (p *Provider) Search(ctx context.Context, query string) ([]domain.Series, error) {
	reqURL := fmt.Sprintf("%s/search-comic?keyword=%s", p.baseURL, url.QueryEscape(strings.TrimSpace(query)))
	doc, err := p.fetchDocument(ctx, reqURL, p.baseURL+"/")
	if err != nil {
		return nil, err
	}
	return p.parseSeriesCards(doc), nil
}

func (p *Provider) Browse(ctx context.Context, opts provider.BrowseOptions) ([]domain.Series, error) {
	page := opts.Page
	if page <= 0 {
		page = 1
	}

	var path string
	if opts.Tag != nil && strings.TrimSpace(opts.Tag.ID) != "" {
		tagID := strings.Trim(strings.TrimSpace(opts.Tag.ID), "/")
		path = "/" + tagID
	} else {
		switch opts.Sort {
		case domain.SortRecent:
			path = "/new-comic"
		default:
			path = "/popular-comic"
		}
	}

	reqURL := p.baseURL + path
	if page > 1 {
		reqURL = fmt.Sprintf("%s?page=%d", reqURL, page)
	}

	doc, err := p.fetchDocument(ctx, reqURL, p.baseURL+"/")
	if err != nil {
		return nil, err
	}
	return p.parseSeriesCards(doc), nil
}

func (p *Provider) GetTags(ctx context.Context) ([]domain.Tag, error) {
	doc, err := p.fetchDocument(ctx, p.baseURL+"/genres", p.baseURL+"/")
	if err != nil {
		return nil, err
	}

	var tags []domain.Tag
	seen := make(map[string]bool)

	doc.Find(".megamenu a[href]").Each(func(_ int, a *goquery.Selection) {
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		label := strings.TrimSpace(a.Text())
		if label == "" {
			return
		}

		tagID := extractTagSlug(href)
		if tagID == "" || seen[tagID] {
			return
		}
		seen[tagID] = true

		tags = append(tags, domain.Tag{
			ID:    tagID,
			Label: label,
		})
	})

	return tags, nil
}

func (p *Provider) GetChapters(ctx context.Context, series domain.Series) ([]domain.Chapter, error) {
	if strings.TrimSpace(series.URL) == "" {
		return nil, fmt.Errorf("series URL is required")
	}

	type rawChapter struct {
		id    string
		title string
		url   string
		num   *float64
	}

	var raw []rawChapter
	seenChapters := make(map[string]bool)
	visitedPages := make(map[string]bool)

	nextURL := series.URL
	for pageCount := 0; nextURL != "" && pageCount < maxChapterPages; pageCount++ {
		if visitedPages[nextURL] {
			break
		}
		visitedPages[nextURL] = true

		doc, err := p.fetchDocument(ctx, nextURL, series.URL)
		if err != nil {
			if pageCount == 0 {
				return nil, err
			}
			break
		}

		doc.Find("#nt_listchapter li.row .chapter a[href]").Each(func(_ int, a *goquery.Selection) {
			href, ok := a.Attr("href")
			if !ok {
				return
			}
			fullURL := p.resolveRelativeURL(nextURL, href)
			if fullURL == "" || seenChapters[fullURL] {
				return
			}
			seenChapters[fullURL] = true

			title := strings.TrimSpace(a.Text())
			if title == "" {
				title = extractLastSegment(fullURL)
			}

			raw = append(raw, rawChapter{
				id:    extractLastSegment(fullURL),
				title: title,
				url:   fullURL,
				num:   parseIssueNumber(title, fullURL),
			})
		})

		nextURL = p.findNextChapterPage(doc, nextURL, visitedPages)
	}

	// XoxoComic lists issues newest-first; reverse into ascending reading order.
	slices.Reverse(raw)

	chapters := make([]domain.Chapter, 0, len(raw))
	for i, item := range raw {
		chapters = append(chapters, domain.Chapter{
			ID:            item.id,
			SeriesID:      series.ID,
			Title:         item.title,
			URL:           item.url,
			OriginalLabel: item.title,
			Number:        item.num,
			Index:         i,
		})
	}

	return chapters, nil
}

func (p *Provider) GetPages(ctx context.Context, chapter domain.Chapter) ([]domain.Page, error) {
	if strings.TrimSpace(chapter.URL) == "" {
		return nil, fmt.Errorf("chapter URL is required")
	}

	allURL := ensureAllPagesURL(chapter.URL)
	doc, err := p.fetchDocument(ctx, allURL, chapter.URL)
	if err != nil {
		return nil, err
	}

	var pages []domain.Page
	seen := make(map[string]bool)

	doc.Find(".page-chapter img").Each(func(_ int, img *goquery.Selection) {
		rawSrc := pickImageAttr(img)
		if rawSrc == "" || strings.HasPrefix(rawSrc, "data:") {
			return
		}
		fullURL := p.resolveRelativeURL(allURL, rawSrc)
		if fullURL == "" || seen[fullURL] {
			return
		}
		seen[fullURL] = true

		headers := make(http.Header)
		headers.Set("Referer", allURL)

		pages = append(pages, domain.Page{
			URL:     fullURL,
			Index:   len(pages),
			Headers: headers,
		})
	})

	return pages, nil
}

func (p *Provider) fetchDocument(ctx context.Context, reqURL string, referer string) (*goquery.Document, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("executing request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %s", resp.Status)
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("parsing html: %w", err)
	}
	return doc, nil
}

func (p *Provider) parseSeriesCards(doc *goquery.Document) []domain.Series {
	var results []domain.Series
	seen := make(map[string]bool)

	doc.Find(".items .item").Each(func(_ int, item *goquery.Selection) {
		a := item.Find("h3 a[href]").First()
		if a.Length() == 0 {
			a = item.Find("a.jtip[href]").First()
		}
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		title := strings.TrimSpace(a.Text())
		if title == "" {
			return
		}

		fullURL := p.resolveURL(href)
		if fullURL == "" || seen[fullURL] {
			return
		}
		seen[fullURL] = true

		results = append(results, domain.Series{
			ID:    extractLastSegment(fullURL),
			Title: title,
			URL:   fullURL,
		})
	})

	return results
}

func (p *Provider) findNextChapterPage(doc *goquery.Document, currentURL string, visited map[string]bool) string {
	var next string
	doc.Find(".pagination a[href]").EachWithBreak(func(_ int, a *goquery.Selection) bool {
		text := strings.TrimSpace(a.Text())
		if text != "»" && !strings.EqualFold(text, "next") {
			return true
		}
		href, ok := a.Attr("href")
		if !ok || strings.TrimSpace(href) == "" {
			return true
		}
		resolved := p.resolveRelativeURL(currentURL, href)
		if resolved != "" && !visited[resolved] {
			next = resolved
			return false
		}
		return true
	})
	return next
}

func (p *Provider) resolveURL(raw string) string {
	return p.resolveRelativeURL(p.baseURL+"/", raw)
}

func (p *Provider) resolveRelativeURL(baseRaw, rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ""
	}
	if strings.HasPrefix(rel, "//") {
		return "https:" + rel
	}
	base, err := url.Parse(baseRaw)
	if err != nil {
		return rel
	}
	ref, err := url.Parse(rel)
	if err != nil {
		return rel
	}
	return base.ResolveReference(ref).String()
}

func ensureAllPagesURL(chapterURL string) string {
	u, err := url.Parse(chapterURL)
	if err != nil {
		trimmed := strings.TrimRight(chapterURL, "/")
		if strings.HasSuffix(trimmed, "/all") {
			return trimmed
		}
		return trimmed + "/all"
	}
	trimmedPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(trimmedPath, "/all") {
		u.Path = trimmedPath + "/all"
	}
	return u.String()
}

func pickImageAttr(img *goquery.Selection) string {
	for _, attr := range []string{"data-original", "data-src", "src"} {
		if val, ok := img.Attr(attr); ok {
			val = strings.TrimSpace(val)
			if val != "" && !strings.HasPrefix(val, "data:") {
				return val
			}
		}
	}
	return ""
}

func extractTagSlug(href string) string {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return ""
	}
	slug := strings.Trim(u.Path, "/")
	if slug == "" || strings.Contains(slug, "/") {
		return ""
	}
	return slug
}

func extractLastSegment(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	trimmed := strings.Trim(u.Path, "/")
	if trimmed == "" {
		return rawURL
	}
	parts := strings.Split(trimmed, "/")
	return parts[len(parts)-1]
}

func parseIssueNumber(title, chapterURL string) *float64 {
	if m := reIssueTitle.FindStringSubmatch(title); len(m) > 1 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			return &n
		}
	}
	if m := reIssueSlug.FindStringSubmatch(chapterURL); len(m) > 1 {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil {
			return &n
		}
	}
	return domain.ParseChapterNumber(title)
}
