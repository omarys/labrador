package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/tui"
)

// App encapsulates dependencies for CLI execution.
type App struct {
	Registry   *provider.Registry
	Downloader *downloader.Downloader
	Stdout     io.Writer
	Stderr     io.Writer
}

// New creates an App instance with standard IO streams.
func New(reg *provider.Registry, dl *downloader.Downloader) *App {
	return &App{
		Registry:   reg,
		Downloader: dl,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	}
}

// Run executes the application based on arguments.
func (a *App) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return a.printUsage()
	}

	subcommand := args[0]
	subArgs := args[1:]

	switch subcommand {
	case "search":
		return a.runSearch(ctx, subArgs)
	case "fetch":
		return a.runFetch(ctx, subArgs)
	case "browse":
		return a.runBrowse(ctx, subArgs)
	case "tags":
		return a.runTags(ctx, subArgs)
	case "providers":
		return a.runProviders(ctx, subArgs)
	case "resume", "queue":
		return a.runResume(ctx, subArgs)
	case "select":
		return a.runSelect(ctx, subArgs)
	case "chapters":
		return a.runChapters(ctx, subArgs)
	case "open":
		return a.runOpen(ctx, subArgs)
	case "help", "-h", "--help":
		return a.printUsage()
	default:
		return fmt.Errorf("unknown command: %s (run 'labrador help' for usage)", subcommand)
	}
}

func (a *App) printUsage() error {
	usage := `Labrador - Webcomic Scraper & CBZ Archiver

Usage:
  labrador <command> [options]

Commands:
  search <query> [--provider <id>] [--json]
      Search for series by title across providers.

  fetch --url <series_or_chapter_url> --chapter <num> [--output-dir <path>] [--json]
      Download chapter pages and package into a .cbz archive.

  browse [--provider <id>] [--tag <id>] [--sort popular|recent] [--page <n>] [--json]
      Browse a provider's catalog by genre or sort order.

  tags --provider <id> [--json]
      List a provider's tag IDs, for use with browse --tag.

  providers [--json]
      List all available providers and their capabilities.

  chapters --url <series_url> [--json]
      List all available remote chapters for a series URL.

  open --url <series_url> [--title <title>] [--output-dir <path>]
      Open a series directly into Labrador's interactive TUI chapter listing.
  `
	_, _ = fmt.Fprint(a.Stdout, usage)
	return nil
}

func (a *App) runSearch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	providerID := fs.String("provider", "", "Optional provider ID filter")
	jsonOutput := fs.Bool("json", false, "Output results as JSON")

	// Separate flags from positional search terms so flags work anywhere in the command
	var flagArgs, positionalArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			if (arg == "--provider" || arg == "-provider") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		} else {
			positionalArgs = append(positionalArgs, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return err
	}

	query := strings.TrimSpace(strings.Join(positionalArgs, " "))
	if query == "" {
		return fmt.Errorf("search query required")
	}

	var providersToSearch []provider.Provider
	if *providerID != "" {
		p, ok := a.Registry.Get(*providerID)
		if !ok {
			return fmt.Errorf("provider %s not found", *providerID)
		}
		providersToSearch = append(providersToSearch, p)
	} else {
		providersToSearch = a.Registry.All()
	}

	type searchResultItem struct {
		ProviderID   string `json:"provider_id"`
		ProviderName string `json:"provider_name"`
		domain.Series
	}

	var allResults []searchResultItem
	for _, p := range providersToSearch {
		if !p.Capabilities().CanSearch {
			continue
		}
		results, err := p.Search(ctx, query)
		if err != nil {
			_, _ = fmt.Fprintf(a.Stderr, "Warning: search on provider %s failed: %v\n", p.Name(), err)
			continue
		}
		for _, s := range results {
			allResults = append(allResults, searchResultItem{
				ProviderID:   p.ID(),
				ProviderName: p.Name(),
				Series:       s,
			})
		}
	}

	if *jsonOutput {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(allResults)
	}

	if len(allResults) == 0 {
		_, _ = fmt.Fprintf(a.Stdout, "No series found for query: %s\n", query)
		return nil
	}

	for _, item := range allResults {
		_, _ = fmt.Fprintf(a.Stdout, "[%s] %s (%s)\n    URL: %s\n", item.ProviderName, item.Title, item.ID, item.URL)
	}

	return nil
}

func (a *App) runFetch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	seriesFlag := fs.String("series", "", "Series title (for automated provider search/resolution)")
	urlFlag := fs.String("url", "", "Series or Chapter URL")
	chapterFlag := fs.String("chapter", "", "Chapter number or title (e.g. 105 or 105.5)")
	outputDir := fs.String("output-dir", "", "Target library directory")
	seriesDir := fs.String("series-dir", "", "Target series directory (downloads directly inside without extra subfolder)")
	outputFile := fs.String("output-file", "", "Target .cbz file path:")
	forceFlag := fs.Bool("force", false, "Overwrite existing .cbz file if already downloaded")
	jsonOutput := fs.Bool("json", false, "Output result as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	var prov provider.Provider
	var series domain.Series
	var chapters []domain.Chapter

	if *urlFlag != "" {
		p, ok := a.Registry.FindByURL(*urlFlag)
		if !ok {
			return fmt.Errorf("no registered provider matches URL: %s", *urlFlag)
		}
		prov = p
		series = domain.Series{URL: *urlFlag}
		if *seriesFlag != "" {
			series.Title = *seriesFlag
		}

		chaps, err := prov.GetChapters(ctx, series)
		if err != nil {
			return fmt.Errorf("fetching chapters: %w", err)
		}
		chapters = chaps
	} else if *seriesFlag != "" {
		// Resolve series across registered providers (Dewey headless flow)
		_, _ = fmt.Fprintf(a.Stderr, "Searching providers for series: %s\n", *seriesFlag)

		// Prioritize preferred providers first
		preferredOrder := []string{"weebcentral", "mangakatana", "mangadistrict", "private_gallery"}
		allProviders := a.Registry.List()
		var sortedProviders []provider.Provider
		for _, id := range preferredOrder {
			if p, ok := a.Registry.Get(id); ok && p.Capabilities().CanSearch {
				sortedProviders = append(sortedProviders, p)
			}
		}
		for _, p := range allProviders {
			if !slices.Contains(preferredOrder, p.ID()) && p.Capabilities().CanSearch {
				sortedProviders = append(sortedProviders, p)
			}
		}

		targetNum, hasNum := 0.0, false
		if *chapterFlag != "" {
			if n, err := strconv.ParseFloat(*chapterFlag, 64); err == nil {
				targetNum = n
				hasNum = true
			}
		}

		for _, p := range sortedProviders {
			res, err := p.Search(ctx, *seriesFlag)
			if err != nil || len(res) == 0 {
				continue
			}

			// Find best match in provider's search results
			for _, s := range res {
				chaps, err := p.GetChapters(ctx, s)
				if err != nil || len(chaps) == 0 {
					continue
				}

				// If a specific chapter was requested, make sure this provider actually has it!
				if *chapterFlag != "" {
					hasTarget := false
					for _, ch := range chaps {
						if matchChapter(ch, *chapterFlag, targetNum, hasNum) {
							hasTarget = true
							break
						}
					}
					if !hasTarget {
						continue // Provider is missing requested chapter; try next
					}
				}

				prov = p
				series = s
				chapters = chaps
				_, _ = fmt.Fprintf(a.Stderr, "Resolved series '%s' on provider %s\n", s.Title, p.Name())
				break
			}
			if prov != nil {
				break
			}
		}
		if prov == nil {
			return fmt.Errorf("could not resolve series '%s' on any registered provider", *seriesFlag)
		}
	} else {
		return fmt.Errorf("either --url or --series is required")
	}

	if len(chapters) == 0 {
		return fmt.Errorf("no chapters found for series %s", series.Title)
	}

	// Find the requested chapter
	var targetChapter *domain.Chapter
	// If --url already points directly to a specific chapter, prefer that exact
	// chapter over numeric/title matching (volume-prefixed titles like "V1C5"
	// do not parse to their ordinal chapter number).
	if *urlFlag != "" {
		for i := range chapters {
			if matchChapterURL(chapters[i].URL, *urlFlag) {
				targetChapter = &chapters[i]
				break
			}
		}
	}
	if targetChapter == nil && *chapterFlag != "" {
		targetNum, parseErr := strconv.ParseFloat(*chapterFlag, 64)
		hasNum := parseErr == nil
		for i := range chapters {
			if matchChapter(chapters[i], *chapterFlag, targetNum, hasNum) {
				targetChapter = &chapters[i]
				break
			}
		}
	} else if targetChapter == nil {
		// Default to first chapter if none specified
		targetChapter = &chapters[0]
	}

	if targetChapter == nil {
		return fmt.Errorf("chapter %s not found in series", *chapterFlag)
	}

	_, _ = fmt.Fprintf(a.Stderr, "Downloading %s...\n", targetChapter.Title)

	// Execute download
	res, err := a.Downloader.DownloadChapter(ctx, prov, series, *targetChapter, downloader.DownloadOptions{
		OutputDir:  *outputDir,
		SeriesDir:  *seriesDir,
		OutputFile: *outputFile,
		Force:      *forceFlag,
	})
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}

	// If invoked by Dewey (--series present) or --json requested, emit clean JSON on stdout
	if *jsonOutput || *seriesFlag != "" {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}

	// Prose chapters have no pages: report the unit the file actually has.
	unit := fmt.Sprintf("%d pages", res.PageCount)
	if prov.Capabilities().Media == domain.MediaText {
		unit = "prose, Markdown"
	}

	if res.Skipped {
		_, _ = fmt.Fprintf(a.Stdout, "Skipped (already downloaded): %s (%s)\n", res.FilePath, unit)
		return nil
	}

	_, _ = fmt.Fprintf(a.Stdout, "Saved chapter to: %s (%s)\nURL: %s\n", res.FilePath, unit, res.FetchURL)
	return nil
}

func (a *App) runBrowse(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("browse", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	providerID := fs.String("provider", "", "Provider ID to browse (required)")
	tagID := fs.String("tag", "", "Optional tag ID")
	sortStr := fs.String("sort", "popular", "Sort order: popular | recent")
	page := fs.Int("page", 1, "Page number")
	jsonOutput := fs.Bool("json", false, "Output results as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *providerID == "" {
		return fmt.Errorf("--provider is required for browse")
	}

	prov, ok := a.Registry.Get(*providerID)
	if !ok {
		return fmt.Errorf("provider %s not found", *providerID)
	}

	var tag *domain.Tag
	if *tagID != "" {
		tag = &domain.Tag{ID: *tagID}
	}

	sortOrder, err := parseSortOrder(*sortStr, prov)
	if err != nil {
		return err
	}

	results, err := prov.Browse(ctx, provider.BrowseOptions{
		Tag:  tag,
		Sort: sortOrder,
		Page: *page,
	})
	if err != nil {
		return fmt.Errorf("browsing provider: %w", err)
	}

	if *jsonOutput {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}

	for _, s := range results {
		_, _ = fmt.Fprintf(a.Stdout, "[%s] %s\n    URL: %s\n", prov.Name(), s.Title, s.URL)
	}

	return nil
}

// parseSortOrder validates a --sort value against the provider's declared
// capabilities, so an unsupported order is rejected instead of silently
// collapsing to popular.
func parseSortOrder(value string, prov provider.Provider) (domain.SortOrder, error) {
	sortOrder := domain.SortOrder(value)
	if sortOrder == "" {
		sortOrder = domain.SortPopular
	}

	supported := prov.Capabilities().SupportedSorts
	if len(supported) == 0 {
		return sortOrder, nil
	}

	for _, s := range supported {
		if s == sortOrder {
			return sortOrder, nil
		}
	}

	names := make([]string, len(supported))
	for i, s := range supported {
		names[i] = string(s)
	}
	return "", fmt.Errorf("sort %q is not supported by provider %s (supported: %s)",
		value, prov.ID(), strings.Join(names, ", "))
}

func (a *App) runTags(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("tags", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	providerID := fs.String("provider", "", "Provider ID whose tags to list (required)")
	jsonOutput := fs.Bool("json", false, "Output results as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *providerID == "" {
		return fmt.Errorf("--provider is required for tags")
	}

	prov, ok := a.Registry.Get(*providerID)
	if !ok {
		return fmt.Errorf("provider %s not found", *providerID)
	}
	if !prov.Capabilities().HasTags {
		return fmt.Errorf("provider %s does not support tag filtering", *providerID)
	}

	tags, err := prov.GetTags(ctx)
	if err != nil {
		return fmt.Errorf("fetching tags: %w", err)
	}

	if *jsonOutput {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(tags)
	}

	for _, tag := range tags {
		_, _ = fmt.Fprintf(a.Stdout, "%s\t%s\n", tag.ID, tag.Label)
	}

	return nil
}

func (a *App) runProviders(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("providers", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	jsonOutput := fs.Bool("json", false, "Output results as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	type providerSummary struct {
		ID           string                `json:"id"`
		Name         string                `json:"name"`
		Capabilities provider.Capabilities `json:"capabilities"`
	}

	var summaries []providerSummary
	for _, p := range a.Registry.All() {
		summaries = append(summaries, providerSummary{
			ID:           p.ID(),
			Name:         p.Name(),
			Capabilities: p.Capabilities(),
		})
	}

	if *jsonOutput {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(summaries)
	}

	for _, s := range summaries {
		_, _ = fmt.Fprintf(a.Stdout, "• %s (%s) - Search: %t, Browse: %t\n", s.Name, s.ID, s.Capabilities.CanSearch, s.Capabilities.CanBrowse)
	}

	return nil
}

func (a *App) runResume(ctx context.Context, _ []string) error {
	cacheDir := os.Getenv("XDG_CACHE_HOME")
	if cacheDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			cacheDir = "/tmp/labrador"
		} else {
			cacheDir = filepath.Join(home, ".cache", "labrador")
		}
	} else {
		cacheDir = filepath.Join(cacheDir, "labrador")
	}
	cacheFile := filepath.Join(cacheDir, "queue.json")

	data, err := os.ReadFile(cacheFile)
	if err != nil {
		if os.IsNotExist(err) {
			_, _ = fmt.Fprintln(a.Stdout, "No pending downloads in queue.")
			return nil
		}
		return fmt.Errorf("reading queue cache: %w", err)
	}

	type persistedItem struct {
		ID           string         `json:"id"`
		ProviderID   string         `json:"provider_id"`
		ProviderName string         `json:"provider_name"`
		Series       domain.Series  `json:"series"`
		Chapter      domain.Chapter `json:"chapter"`
	}

	var items []persistedItem
	if err := json.Unmarshal(data, &items); err != nil {
		return fmt.Errorf("parsing queue cache: %w", err)
	}

	if len(items) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "No pending downloads in queue.")
		_ = os.Remove(cacheFile)
		return nil
	}

	_, _ = fmt.Fprintf(a.Stdout, "Resuming %d download(s) from queue...\n\n", len(items))

	var remaining []persistedItem
	for i, item := range items {
		prov, ok := a.Registry.Get(item.ProviderID)
		if !ok {
			_, _ = fmt.Fprintf(a.Stderr, "[%d/%d] Provider %s not found for %s, skipping\n", i+1, len(items), item.ProviderID, item.Chapter.Title)
			remaining = append(remaining, item)
			continue
		}

		_, _ = fmt.Fprintf(a.Stdout, "[%d/%d] Downloading %s - %s (%s)... ", i+1, len(items), item.Series.Title, item.Chapter.Title, prov.Name())

		res, err := a.Downloader.DownloadChapter(ctx, prov, item.Series, item.Chapter, downloader.DownloadOptions{})
		if err != nil {
			_, _ = fmt.Fprintf(a.Stdout, "FAILED: %v\n", err)
			remaining = append(remaining, item)
		} else if res.Skipped {
			_, _ = fmt.Fprintf(a.Stdout, "SKIPPED (already exists -> %s)\n", res.FilePath)
		} else {
			_, _ = fmt.Fprintf(a.Stdout, "DONE! (%d pages -> %s)\n", res.PageCount, res.FilePath)
		}

		// Update cache file after each item
		if len(remaining) > 0 {
			updatedData, _ := json.MarshalIndent(remaining, "", "  ")
			_ = os.WriteFile(cacheFile, updatedData, 0644)
		} else {
			_ = os.Remove(cacheFile)
		}
	}

	if len(remaining) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "\nAll queued downloads completed successfully!")
		_ = os.Remove(cacheFile)
	} else {
		_, _ = fmt.Fprintf(a.Stdout, "\nCompleted with %d failed item(s) remaining in queue.\n", len(remaining))
	}
	return nil
}

func (a *App) runSelect(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("select", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	queryFlag := fs.String("query", "", "Series title to search across all providers")
	providersFlag := fs.String("providers", "", "Comma-separated provider ids to pre-check in the provider screen")
	outputFile := fs.String("output-file", "", "Optional file path to write chosen series URL")
	jsonOutput := fs.Bool("json", false, "Output result as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}

	query := *queryFlag
	if query == "" && len(fs.Args()) > 0 {
		query = strings.Join(fs.Args(), " ")
	}

	chosen, err := tui.RunSelect(ctx, a.Registry, a.Downloader, query, splitProviderList(*providersFlag))
	if err != nil {
		return fmt.Errorf("select failed: %w", err)
	}

	if chosen == nil || chosen.URL == "" {
		return nil // User cancelled
	}

	if *outputFile != "" {
		if *jsonOutput {
			data, _ := json.Marshal(chosen)
			_ = os.WriteFile(*outputFile, data, 0644)
		} else {
			_ = os.WriteFile(*outputFile, []byte(chosen.URL), 0644)
		}
	}

	if *jsonOutput {
		enc := json.NewEncoder(a.Stdout)
		return enc.Encode(chosen)
	}

	_, _ = fmt.Fprintln(a.Stdout, chosen.URL)
	return nil
}

func matchChapterURL(chapterURL, targetURL string) bool {
	a := strings.TrimRight(strings.TrimSpace(chapterURL), "/")
	b := strings.TrimRight(strings.TrimSpace(targetURL), "/")
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	// Handle domain aliases (e.g. novelarchive.cc vs novelarchive.st):
	// if both URLs are valid and share the exact same non-empty path + query
	// (where query is non-empty or path has multiple segments), they refer to
	// the same chapter.
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	return ua.Path == ub.Path && ua.RawQuery == ub.RawQuery && (ua.RawQuery != "" || ua.Path != "")
}

func matchChapter(ch domain.Chapter, targetStr string, targetNum float64, hasNum bool) bool {
	if hasNum {
		if ch.Number != nil && math.Abs(*ch.Number-targetNum) < 0.001 {
			return true
		}
		if n := domain.ParseChapterNumber(ch.Title); n != nil && math.Abs(*n-targetNum) < 0.001 {
			return true
		}
	}
	if strings.EqualFold(ch.Title, targetStr) {
		return true
	}
	targetTrimmed := strings.TrimSuffix(targetStr, ".0")
	if strings.EqualFold(ch.Title, targetTrimmed) {
		return true
	}
	if ch.ID != "" && (strings.EqualFold(ch.ID, targetStr) || strings.EqualFold(ch.ID, targetTrimmed)) {
		return true
	}
	return false
}

type chapterResultJSON struct {
	ID            string   `json:"id"`
	SeriesID      string   `json:"series_id,omitempty"`
	Title         string   `json:"title"`
	URL           string   `json:"url"`
	Number        *float64 `json:"number,omitempty"`
	Index         int      `json:"index"`
	OriginalLabel string   `json:"original_label,omitempty"`
}

func (a *App) runChapters(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("chapters", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	urlFlag := fs.String("url", "", "Series URL to fetch chapters for")
	seriesFlag := fs.String("series", "", "Series title to search and fetch chapters for")
	jsonOutput := fs.Bool("json", false, "Output results as JSON")

	// Separate flags from positional args if any
	var flagsOnly, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flagsOnly = append(flagsOnly, arg)
			if (arg == "--url" || arg == "-url" || arg == "--series" || arg == "-series") && i+1 < len(args) {
				i++
				flagsOnly = append(flagsOnly, args[i])
			}
		} else {
			posArgs = append(posArgs, arg)
		}
	}

	if err := fs.Parse(flagsOnly); err != nil {
		return err
	}

	if *urlFlag == "" && len(posArgs) > 0 && strings.HasPrefix(posArgs[0], "http") {
		*urlFlag = posArgs[0]
	}

	if *urlFlag == "" && *seriesFlag == "" && len(posArgs) > 0 {
		*seriesFlag = strings.Join(posArgs, " ")
	}

	if *urlFlag == "" && *seriesFlag == "" {
		return fmt.Errorf("either --url or --series is required")
	}

	var prov provider.Provider
	var series domain.Series

	if *urlFlag != "" {
		p, ok := a.Registry.FindByURL(*urlFlag)
		if !ok {
			return fmt.Errorf("no registered provider matches URL: %s", *urlFlag)
		}
		prov = p
		series = domain.Series{URL: *urlFlag}
		if *seriesFlag != "" {
			series.Title = *seriesFlag
		}
	} else {
		preferredOrder := []string{"weebcentral", "mangakatana", "mangadistrict", "private_gallery"}
		allProviders := a.Registry.List()
		var sortedProviders []provider.Provider
		for _, id := range preferredOrder {
			if p, ok := a.Registry.Get(id); ok && p.Capabilities().CanSearch {
				sortedProviders = append(sortedProviders, p)
			}
		}
		for _, p := range allProviders {
			if !slices.Contains(preferredOrder, p.ID()) && p.Capabilities().CanSearch {
				sortedProviders = append(sortedProviders, p)
			}
		}

		for _, p := range sortedProviders {
			res, err := p.Search(ctx, *seriesFlag)
			if err != nil || len(res) == 0 {
				continue
			}
			prov = p
			series = res[0]
			break
		}
		if prov == nil {
			return fmt.Errorf("no series found matching: %s", *seriesFlag)
		}
	}

	chapters, err := prov.GetChapters(ctx, series)
	if err != nil {
		return fmt.Errorf("fetching chapters: %w", err)
	}

	if *jsonOutput {
		var out []chapterResultJSON
		for _, ch := range chapters {
			out = append(out, chapterResultJSON{
				ID:            ch.ID,
				SeriesID:      ch.SeriesID,
				Title:         ch.Title,
				URL:           ch.URL,
				Number:        ch.Number,
				Index:         ch.Index,
				OriginalLabel: ch.OriginalLabel,
			})
		}
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	for _, ch := range chapters {
		numStr := ""
		if ch.Number != nil {
			numStr = fmt.Sprintf("Ch. %.1f - ", *ch.Number)
		}
		_, _ = fmt.Fprintf(a.Stdout, "%s%s (%s)\n", numStr, ch.Title, ch.URL)
	}
	return nil
}

func (a *App) runOpen(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)

	urlFlag := fs.String("url", "", "Series URL to open in TUI chapter listing")
	titleFlag := fs.String("title", "", "Optional series title")
	seriesDirFlag := fs.String("series-dir", "", "Target series directory (downloads directly inside without extra subfolder)")
	outputDirFlag := fs.String("output-dir", "", "Optional directory for downloaded chapters")

	// Separate flags from positional args
	var flagsOnly, posArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flagsOnly = append(flagsOnly, arg)
			if (arg == "--url" || arg == "-url" || arg == "--title" || arg == "-title" || arg == "--series-dir" || arg == "-series-dir" || arg == "--output-dir" || arg == "-output-dir") && i+1 < len(args) {
				i++
				flagsOnly = append(flagsOnly, args[i])
			}
		} else {
			posArgs = append(posArgs, arg)
		}
	}

	if err := fs.Parse(flagsOnly); err != nil {
		return err
	}

	if *urlFlag == "" && len(posArgs) > 0 && strings.HasPrefix(posArgs[0], "http") {
		*urlFlag = posArgs[0]
	}

	if *urlFlag == "" {
		return fmt.Errorf("--url is required")
	}

	targetDir := *seriesDirFlag
	if targetDir == "" {
		targetDir = *outputDirFlag
	}

	return tui.RunChapters(ctx, a.Registry, a.Downloader, *urlFlag, *titleFlag, targetDir)
}

// splitProviderList turns a comma-separated provider id list into ids, dropping
// blanks so "--providers a,,b" and trailing commas behave sanely.
func splitProviderList(raw string) []string {
	var ids []string
	for _, part := range strings.Split(raw, ",") {
		if id := strings.TrimSpace(part); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
