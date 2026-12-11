package provider

import (
	"context"
	"time"

	"github.com/omarys/labrador/internal/domain"
)

// Capabilities declares what features and filters a Provider supports.
type Capabilities struct {
	CanSearch      bool               `json:"can_search"`
	CanBrowse      bool               `json:"can_browse"`
	SupportedSorts []domain.SortOrder `json:"supported_sorts,omitempty"`
	HasTags        bool               `json:"has_tags"`
	// Media declares how chapters are archived. Empty means domain.MediaImage.
	Media domain.MediaType `json:"media,omitempty"`
	// MaxConcurrentDownloads caps how many chapter downloads may run at once
	// for this provider. Zero uses the downloader default.
	MaxConcurrentDownloads int `json:"max_concurrent_downloads,omitempty"`
	// RequestDelay is the minimum interval between consecutive chapter requests
	// for this provider. Zero disables pacing.
	RequestDelay time.Duration `json:"request_delay,omitempty"`
}

// IsText reports whether this provider's chapters are prose rather than page
// images, and must therefore be downloaded as plain text.
func (c Capabilities) IsText() bool {
	return c.Media == domain.MediaText
}

// BrowseOptions defines parameters for browsing a Provider catalog.
type BrowseOptions struct {
	Tag  *domain.Tag      `json:"tag,omitempty"`
	Sort domain.SortOrder `json:"sort,omitempty"`
	Page int              `json:"page,omitempty"`
}

// Provider represents a webcomic source implementation.
type Provider interface {
	// ID returns the unique identifier for this provider (e.g. "mangadex").
	ID() string

	// Name returns the human-readable name of the provider (e.g. "MangaDex").
	Name() string

	// Capabilities returns the feature manifest for this provider.
	Capabilities() Capabilities

	// MatchesURL reports whether this provider handles the given webcomic URL.
	MatchesURL(rawURL string) bool

	// Search queries the provider for series matching the search string.
	Search(ctx context.Context, query string) ([]domain.Series, error)

	// Browse lists series from the provider according to the given filter and sort options.
	Browse(ctx context.Context, opts BrowseOptions) ([]domain.Series, error)

	// GetTags returns the list of available genres/tags for filtering.
	GetTags(ctx context.Context) ([]domain.Tag, error)

	// GetChapters returns the ordered list of chapters for a given series.
	GetChapters(ctx context.Context, series domain.Series) ([]domain.Chapter, error)

	// GetPages returns the ordered list of image pages for a given chapter.
	GetPages(ctx context.Context, chapter domain.Chapter) ([]domain.Page, error)
}

// TextProvider is implemented by providers whose chapters are prose rather than
// page images (light novels). A provider that declares domain.MediaText in its
// Capabilities must also implement this interface.
type TextProvider interface {
	// GetChapterText returns the chapter body as Markdown: paragraphs separated
	// by one blank line, with inline emphasis as *emphasis*, **strong**, and
	// [text](url) links. The writer that persists the chapter prepends the
	// heading, so providers must not emit one.
	GetChapterText(ctx context.Context, chapter domain.Chapter) (string, error)
}
