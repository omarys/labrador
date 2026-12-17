// Package readnovelfull implements a text (light novel) provider for readnovelfull.com.
package readnovelfull

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/htmlmd"
	"github.com/omarys/labrador/internal/provider"
)

const (
	ID             = "readnovelfull"
	Name           = "ReadNovelFull"
	DefaultBaseURL = "https://readnovelfull.com"
)

// ErrTextOnly is returned by GetPages, which does not apply to prose chapters.
var ErrTextOnly = errors.New("readnovelfull: chapters are text, use GetChapterText")

// Provider implements provider.Provider and provider.TextProvider for readnovelfull.com.
type Provider struct {
	baseURL string
	client  *http.Client
}

func New(client *http.Client) *Provider {
	return NewWithBaseURL(DefaultBaseURL, client)
}

func NewWithBaseURL(baseURL string, client *http.Client) *Provider {
	if client == nil {
		client = http.DefaultClient
	}
	return &Provider{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
	}
}

func (p *Provider) ID() string   { return ID }
func (p *Provider) Name() string { return Name }

func (p *Provider) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		CanSearch:              true,
		CanBrowse:              true,
		SupportedSorts:         []domain.SortOrder{domain.SortPopular, domain.SortRecent},
		HasTags:                true,
		Media:                  domain.MediaText,
		MaxConcurrentDownloads: 1,
		RequestDelay:           2 * time.Second,
	}
}

func (p *Provider) MatchesURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "readnovelfull.com" || strings.HasSuffix(host, ".readnovelfull.com")
}

func (p *Provider) Search(ctx context.Context, query string) ([]domain.Series, error) {
	reqURL := fmt.Sprintf("%s/novel-list/search?keyword=%s", p.baseURL, url.QueryEscape(strings.TrimSpace(query)))
	doc, err := p.fetchDocument(ctx, reqURL, p.baseURL+"/")
	if err != nil {
		return nil, err
	}
	return p.parseSeriesList(doc), nil
}

func (p *Provider) Browse(ctx context.Context, opts provider.BrowseOptions) ([]domain.Series, error) {
	page := opts.Page
	if page <= 0 {
		page = 1
	}

	var path string
	switch {
	case opts.Tag != nil && strings.TrimSpace(opts.Tag.ID) != "":
		path = "/genres/" + url.PathEscape(strings.TrimSpace(opts.Tag.ID))
	case opts.Sort == domain.SortRecent:
		path = "/novel-list/latest-release-novel"
	default:
		path = "/novel-list/most-popular-novel"
	}

	reqURL := p.baseURL + path
	if page > 1 {
		reqURL = fmt.Sprintf("%s?page=%d", reqURL, page)
	}

	doc, err := p.fetchDocument(ctx, reqURL, p.baseURL+"/")
	if err != nil {
		return nil, err
	}
	return p.parseSeriesList(doc), nil
}

func (p *Provider) GetTags(ctx context.Context) ([]domain.Tag, error) {
	doc, err := p.fetchDocument(ctx, p.baseURL+"/", "")
	if err != nil {
		return nil, err
	}

	var tags []domain.Tag
	seen := make(map[string]bool)

	doc.Find(".dropdown-menu a[href*='/genres/']").Each(func(_ int, a *goquery.Selection) {
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		label := strings.TrimSpace(a.Text())
		if label == "" {
			return
		}
		slug := extractAfterPrefix(href, "/genres/")
		if slug == "" || seen[slug] {
			return
		}
		seen[slug] = true
		tags = append(tags, domain.Tag{ID: slug, Label: label})
	})

	return tags, nil
}

func (p *Provider) GetChapters(ctx context.Context, series domain.Series) ([]domain.Chapter, error) {
	if strings.TrimSpace(series.URL) == "" {
		return nil, fmt.Errorf("series URL is required")
	}

	doc, err := p.fetchDocument(ctx, series.URL, p.baseURL+"/")
	if err != nil {
		return nil, err
	}

	novelID, _ := doc.Find("#rating").Attr("data-novel-id")
	novelID = strings.TrimSpace(novelID)
	if novelID == "" {
		return nil, fmt.Errorf("could not find novel id on %s", series.URL)
	}

	ajaxURL := fmt.Sprintf("%s/ajax/chapter-archive?novelId=%s", p.baseURL, url.QueryEscape(novelID))
	chapDoc, err := p.fetchDocument(ctx, ajaxURL, series.URL)
	if err != nil {
		return nil, err
	}

	var chapters []domain.Chapter
	seen := make(map[string]bool)

	chapDoc.Find("ul.list-chapter li a[href]").Each(func(_ int, a *goquery.Selection) {
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		fullURL := p.resolveURL(href)
		if fullURL == "" || seen[fullURL] {
			return
		}
		seen[fullURL] = true

		title := strings.TrimSpace(a.AttrOr("title", ""))
		if title == "" {
			title = strings.TrimSpace(a.Text())
		}
		if title == "" {
			title = extractSlug(fullURL)
		}

		chapters = append(chapters, domain.Chapter{
			ID:            extractSlug(fullURL),
			SeriesID:      series.ID,
			Title:         title,
			URL:           fullURL,
			OriginalLabel: title,
			Number:        domain.ParseChapterNumber(title),
			Index:         len(chapters),
		})
	})

	return chapters, nil
}

func (p *Provider) GetPages(_ context.Context, _ domain.Chapter) ([]domain.Page, error) {
	return nil, ErrTextOnly
}

func (p *Provider) GetChapterText(ctx context.Context, chapter domain.Chapter) (string, error) {
	if strings.TrimSpace(chapter.URL) == "" {
		return "", fmt.Errorf("chapter URL is required")
	}

	doc, err := p.fetchDocument(ctx, chapter.URL, p.baseURL+"/")
	if err != nil {
		return "", err
	}

	content := doc.Find("#chr-content").First()
	if content.Length() == 0 {
		return "", fmt.Errorf("chapter content not found on %s", chapter.URL)
	}

	// Remove injected ads / navigation notices inside #chr-content.
	content.Find("script, style, ins, .ads, .unlock-buttons").Remove()

	md := strings.TrimSpace(htmlmd.Fragment(content))
	if md == "" {
		return "", fmt.Errorf("empty chapter content on %s", chapter.URL)
	}
	return md, nil
}

func (p *Provider) fetchDocument(ctx context.Context, reqURL, referer string) (*goquery.Document, error) {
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

func (p *Provider) parseSeriesList(doc *goquery.Document) []domain.Series {
	var results []domain.Series
	seen := make(map[string]bool)

	doc.Find(".list-novel .row h3.novel-title a[href]").Each(func(_ int, a *goquery.Selection) {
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
			ID:    extractSlug(fullURL),
			Title: title,
			URL:   fullURL,
		})
	})

	return results
}

func (p *Provider) resolveURL(rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ""
	}
	if strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
		return rel
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}
	return p.baseURL + rel
}

func extractSlug(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	trimmed := strings.Trim(u.Path, "/")
	if trimmed == "" {
		return rawURL
	}
	parts := strings.Split(trimmed, "/")
	last := parts[len(parts)-1]
	return strings.TrimSuffix(last, ".html")
}

func extractAfterPrefix(href, prefix string) string {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return ""
	}
	idx := strings.Index(u.Path, prefix)
	if idx < 0 {
		return ""
	}
	rest := strings.Trim(u.Path[idx+len(prefix):], "/")
	if rest == "" || strings.Contains(rest, "/") {
		return ""
	}
	return rest
}
