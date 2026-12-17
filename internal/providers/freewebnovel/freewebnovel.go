// Package freewebnovel implements a text (light novel) provider for freewebnovel.com.
package freewebnovel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/htmlmd"
	"github.com/omarys/labrador/internal/provider"
)

const (
	ID             = "freewebnovel"
	Name           = "FreeWebNovel"
	DefaultBaseURL = "https://freewebnovel.com"

	defaultChapterPageSize = 40
	maxAjaxChapterPageSize = 200
)

// chapterPageDelay paces multi-page chapter listing requests so FreeWebNovel
// does not return HTTP 429 on long novels.
var (
	chapterPageDelay = 500 * time.Millisecond
	rateLimitRetry   = 4 * time.Second
)

var (
	reTotalPage = regexp.MustCompile(`totalPage\s*:\s*(\d+)`)
	rePageSize  = regexp.MustCompile(`pageSize\s*:\s*(\d+)`)
)

// ErrTextOnly is returned by GetPages, which does not apply to prose chapters.
var ErrTextOnly = errors.New("freewebnovel: chapters are text, use GetChapterText")

type ajaxChapterPageResp struct {
	HTML string `json:"html"`
}

// Provider implements provider.Provider and provider.TextProvider for freewebnovel.com.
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
		RequestDelay:           3 * time.Second,
	}
}

func (p *Provider) MatchesURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "freewebnovel.com" || strings.HasSuffix(host, ".freewebnovel.com")
}

func (p *Provider) Search(ctx context.Context, query string) ([]domain.Series, error) {
	q := strings.TrimSpace(query)
	form := url.Values{}
	form.Set("searchkey", q)
	form.Set("keyword", q)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/search", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("creating search request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", p.baseURL+"/")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("executing search request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %s", resp.Status)
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("parsing search html: %w", err)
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
		path = "/genre/" + url.PathEscape(strings.TrimSpace(opts.Tag.ID))
	case opts.Sort == domain.SortRecent:
		path = "/sort/latest-release"
	default:
		path = "/sort/most-popular"
	}

	reqURL := p.baseURL + path
	if page > 1 {
		reqURL = fmt.Sprintf("%s/%d", reqURL, page)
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

	doc.Find("a[href*='/genre/']").Each(func(_ int, a *goquery.Selection) {
		href, ok := a.Attr("href")
		if !ok {
			return
		}
		label := strings.TrimSpace(a.Text())
		if label == "" {
			return
		}
		slug := extractAfterPrefix(href, "/genre/")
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

	totalPages, pageSize := extractChapterPagination(doc)
	if totalPages <= 1 {
		return p.parseChapterLinks(doc.Find("#idData li a[href]"), series.ID), nil
	}

	// FreeWebNovel caps pageSize at 200 server-side; requesting larger pages
	// sequentially cuts request volume by 5x and avoids triggering 429 bursts.
	estChapters := totalPages * pageSize
	reqPageSize := maxAjaxChapterPageSize
	if pageSize > reqPageSize {
		reqPageSize = pageSize
	}
	maxPages := (estChapters + reqPageSize - 1) / reqPageSize
	if maxPages < 1 {
		maxPages = 1
	}

	cleanURL := strings.SplitN(series.URL, "?", 2)[0]
	var all []domain.Chapter
	seen := make(map[string]bool)

	for pageNum := 1; pageNum <= maxPages; pageNum++ {
		if pageNum > 1 && chapterPageDelay > 0 {
			timer := time.NewTimer(chapterPageDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}

		batch, err := p.fetchAjaxChapterPage(ctx, cleanURL, pageNum, reqPageSize, series.ID)
		if err != nil {
			if len(all) == 0 {
				if fallback := p.parseChapterLinks(doc.Find("#idData li a[href]"), series.ID); len(fallback) > 0 {
					return fallback, nil
				}
				return nil, err
			}
			break
		}
		if len(batch) == 0 {
			break
		}

		addedOnPage := 0
		for _, ch := range batch {
			if seen[ch.URL] {
				continue
			}
			seen[ch.URL] = true
			ch.Index = len(all)
			all = append(all, ch)
			addedOnPage++
		}
		if addedOnPage == 0 {
			break
		}
	}

	if len(all) == 0 {
		return p.parseChapterLinks(doc.Find("#idData li a[href]"), series.ID), nil
	}
	return all, nil
}

func (p *Provider) fetchAjaxChapterPage(ctx context.Context, cleanURL string, page, pageSize int, seriesID string) ([]domain.Chapter, error) {
	params := url.Values{}
	params.Set("ajax", "chapters")
	params.Set("page", strconv.Itoa(page))
	params.Set("pageSize", strconv.Itoa(pageSize))

	reqURL := cleanURL + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating ajax chapter request: %w", err)
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", cleanURL)

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("executing ajax chapter request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected ajax status: %s", resp.Status)
	}

	var payload ajaxChapterPageResp
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decoding ajax chapter page %d: %w", page, err)
	}

	fragDoc, err := goquery.NewDocumentFromReader(strings.NewReader(payload.HTML))
	if err != nil {
		return nil, fmt.Errorf("parsing ajax chapter html: %w", err)
	}
	return p.parseChapterLinks(fragDoc.Find("a[href]"), seriesID), nil
}

func (p *Provider) parseChapterLinks(sel *goquery.Selection, seriesID string) []domain.Chapter {
	var chapters []domain.Chapter
	seen := make(map[string]bool)

	sel.Each(func(_ int, a *goquery.Selection) {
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
			SeriesID:      seriesID,
			Title:         title,
			URL:           fullURL,
			OriginalLabel: title,
			Number:        domain.ParseChapterNumber(title),
			Index:         len(chapters),
		})
	})

	return chapters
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

	content := doc.Find(".txt").First()
	if content.Length() == 0 {
		content = doc.Find("#article").First()
	}
	if content.Length() == 0 {
		return "", fmt.Errorf("chapter content not found on %s", chapter.URL)
	}

	content.Find("script, style, ins, .ads").Remove()

	md := strings.TrimSpace(htmlmd.Fragment(content))
	if md == "" {
		return "", fmt.Errorf("empty chapter content on %s", chapter.URL)
	}
	return md, nil
}

func (p *Provider) fetchDocument(ctx context.Context, reqURL, referer string) (*goquery.Document, error) {
	for attempt := 0; attempt < 2; attempt++ {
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

		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			_ = resp.Body.Close()
			if rateLimitRetry > 0 {
				timer := time.NewTimer(rateLimitRetry)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
			}
			continue
		}

		if resp.StatusCode != http.StatusOK {
			status := resp.Status
			_ = resp.Body.Close()
			return nil, fmt.Errorf("unexpected status: %s", status)
		}

		doc, err := goquery.NewDocumentFromReader(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("parsing html: %w", err)
		}
		return doc, nil
	}
	return nil, fmt.Errorf("unexpected status: 429 Too Many Requests")
}

func (p *Provider) parseSeriesList(doc *goquery.Document) []domain.Series {
	var results []domain.Series
	seen := make(map[string]bool)

	doc.Find(".li-row h3.tit a[href]").Each(func(_ int, a *goquery.Selection) {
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

func extractChapterPagination(doc *goquery.Document) (int, int) {
	totalPages := 0
	pageSize := defaultChapterPageSize

	doc.Find("script").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		txt := s.Text()
		if !strings.Contains(txt, "chapterPagination") {
			return true
		}
		if m := reTotalPage.FindStringSubmatch(txt); len(m) > 1 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				totalPages = n
			}
		}
		if m := rePageSize.FindStringSubmatch(txt); len(m) > 1 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				pageSize = n
			}
		}
		return false
	})

	if totalPages <= 0 {
		if opts := doc.Find(".page select option").Length(); opts > 0 {
			totalPages = opts
		} else {
			totalPages = 1
		}
	}
	return totalPages, pageSize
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
	return parts[len(parts)-1]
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
