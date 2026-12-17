// Package mvlempyr implements a text (light novel) provider for mvlempyr.com.
package mvlempyr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/htmlmd"
	"github.com/omarys/labrador/internal/provider"
)

const (
	ID                = "mvlempyr"
	Name              = "MVLEMPYR"
	DefaultBaseURL    = "https://www.mvlempyr.com"
	DefaultAPIBaseURL = "https://chap.heliosarchive.online"

	chapterPageSize = 500
	browsePageSize  = 30
	tagModulus      = 1999999997
)

// ErrTextOnly is returned by GetPages, which does not apply to prose chapters.
var ErrTextOnly = errors.New("mvlempyr: chapters are text, use GetChapterText")

type catalogNovel struct {
	Name            string   `json:"name"`
	Slug            string   `json:"slug"`
	AssociatedNames string   `json:"associated-names"`
	Genre           []string `json:"genre"`
}

type wpChapterPost struct {
	ACF struct {
		ChapterNumber json.RawMessage `json:"chapter_number"`
		ChName        string          `json:"ch_name"`
	} `json:"acf"`
}

// Provider implements provider.Provider and provider.TextProvider for mvlempyr.com.
type Provider struct {
	baseURL    string
	apiBaseURL string
	client     *http.Client

	mu      sync.Mutex
	catalog []catalogNovel
}

func New(client *http.Client) *Provider {
	return NewWithBaseURLs(DefaultBaseURL, DefaultAPIBaseURL, client)
}

func NewWithBaseURLs(baseURL, apiBaseURL string, client *http.Client) *Provider {
	if client == nil {
		client = http.DefaultClient
	}
	return &Provider{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiBaseURL: strings.TrimRight(apiBaseURL, "/"),
		client:     client,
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
	return host == "mvlempyr.com" || strings.HasSuffix(host, ".mvlempyr.com") ||
		host == "mvlempyr.io" || strings.HasSuffix(host, ".mvlempyr.io")
}

func (p *Provider) loadCatalog(ctx context.Context) ([]catalogNovel, error) {
	p.mu.Lock()
	if len(p.catalog) > 0 {
		out := p.catalog
		p.mu.Unlock()
		return out, nil
	}
	p.mu.Unlock()

	reqURL := p.apiBaseURL + "/wp-json/wp/v2/mvl-novels?per_page=10000"
	var novels []catalogNovel
	if err := p.fetchJSON(ctx, reqURL, &novels); err != nil {
		return nil, err
	}

	p.mu.Lock()
	p.catalog = novels
	p.mu.Unlock()
	return novels, nil
}

func (p *Provider) Search(ctx context.Context, query string) ([]domain.Series, error) {
	novels, err := p.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}

	var exact, prefix, contains []domain.Series
	for _, n := range novels {
		if n.Slug == "" || n.Name == "" {
			continue
		}
		nameLower := strings.ToLower(n.Name)
		assocLower := strings.ToLower(n.AssociatedNames)
		s := domain.Series{
			ID:    n.Slug,
			Title: strings.TrimSpace(n.Name),
			URL:   p.baseURL + "/novel/" + n.Slug,
		}
		switch {
		case nameLower == q:
			exact = append(exact, s)
		case strings.HasPrefix(nameLower, q):
			prefix = append(prefix, s)
		case strings.Contains(nameLower, q) || strings.Contains(assocLower, q):
			contains = append(contains, s)
		}
	}

	out := make([]domain.Series, 0, len(exact)+len(prefix)+len(contains))
	out = append(out, exact...)
	out = append(out, prefix...)
	out = append(out, contains...)
	if len(out) > 50 {
		out = out[:50]
	}
	return out, nil
}

func (p *Provider) Browse(ctx context.Context, opts provider.BrowseOptions) ([]domain.Series, error) {
	novels, err := p.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}

	page := opts.Page
	if page <= 0 {
		page = 1
	}

	var tagFilter string
	if opts.Tag != nil {
		tagFilter = strings.ToLower(strings.TrimSpace(opts.Tag.ID))
	}

	filtered := make([]domain.Series, 0, len(novels))
	for _, n := range novels {
		if n.Slug == "" || n.Name == "" {
			continue
		}
		if tagFilter != "" && !hasGenre(n.Genre, tagFilter) {
			continue
		}
		filtered = append(filtered, domain.Series{
			ID:    n.Slug,
			Title: strings.TrimSpace(n.Name),
			URL:   p.baseURL + "/novel/" + n.Slug,
		})
	}

	start := (page - 1) * browsePageSize
	if start >= len(filtered) {
		return nil, nil
	}
	end := min(start+browsePageSize, len(filtered))
	return filtered[start:end], nil
}

func (p *Provider) GetTags(ctx context.Context) ([]domain.Tag, error) {
	novels, err := p.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]string)
	for _, n := range novels {
		for _, g := range n.Genre {
			label := strings.TrimSpace(g)
			if label == "" {
				continue
			}
			id := strings.ToLower(label)
			if _, exists := seen[id]; !exists {
				seen[id] = label
			}
		}
	}

	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	tags := make([]domain.Tag, 0, len(ids))
	for _, id := range ids {
		tags = append(tags, domain.Tag{ID: id, Label: seen[id]})
	}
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

	codeStr := strings.TrimSpace(doc.Find("#novel-code").First().Text())
	code, err := strconv.ParseInt(codeStr, 10, 64)
	if err != nil || code <= 0 {
		return nil, fmt.Errorf("could not parse #novel-code %q on %s", codeStr, series.URL)
	}

	tag := deriveChapterTag(code)

	type rawChapter struct {
		num   float64
		numID string
		title string
	}

	var all []rawChapter
	for page := 1; ; page++ {
		apiURL := fmt.Sprintf("%s/wp-json/wp/v2/posts?tags=%d&per_page=%d&page=%d",
			p.apiBaseURL, tag, chapterPageSize, page)

		var batch []wpChapterPost
		if err := p.fetchJSON(ctx, apiURL, &batch); err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		if len(batch) == 0 {
			break
		}

		for _, post := range batch {
			num, numStr, ok := parseFlexNumber(post.ACF.ChapterNumber)
			if !ok {
				continue
			}
			title := strings.TrimSpace(post.ACF.ChName)
			if title == "" {
				title = fmt.Sprintf("Chapter %s", numStr)
			}
			all = append(all, rawChapter{
				num:   num,
				numID: numStr,
				title: title,
			})
		}

		if len(batch) < chapterPageSize {
			break
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		return all[i].num < all[j].num
	})

	chapters := make([]domain.Chapter, 0, len(all))
	for i, item := range all {
		n := item.num
		chID := fmt.Sprintf("%d-%s", code, item.numID)
		chapters = append(chapters, domain.Chapter{
			ID:            chID,
			SeriesID:      series.ID,
			Title:         item.title,
			URL:           fmt.Sprintf("%s/chapter/%s", p.baseURL, chID),
			OriginalLabel: item.title,
			Number:        &n,
			Index:         i,
		})
	}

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

	content := doc.Find("#chapter-content").First()
	if content.Length() == 0 {
		content = doc.Find("#chapter").First()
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

func (p *Provider) fetchJSON(ctx context.Context, reqURL string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", p.baseURL+"/")

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("executing request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status: %s", resp.Status)
	}

	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return fmt.Errorf("decoding response: %w", err)
	}
	return nil
}

func deriveChapterTag(novelCode int64) int64 {
	res := new(big.Int).Exp(big.NewInt(7), big.NewInt(novelCode), big.NewInt(tagModulus))
	return res.Int64()
}

func parseFlexNumber(raw json.RawMessage) (float64, string, bool) {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	if s == "" || s == "null" {
		return 0, "", false
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, "", false
	}
	return n, s, true
}

func hasGenre(genres []string, wantLower string) bool {
	for _, g := range genres {
		if strings.ToLower(strings.TrimSpace(g)) == wantLower {
			return true
		}
	}
	return false
}
