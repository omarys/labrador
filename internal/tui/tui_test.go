package tui_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/omarys/labrador/internal/domain"
	"github.com/omarys/labrador/internal/downloader"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/tui"
)

type dummyProv struct{}

func (d *dummyProv) ID() string   { return "dummy" }
func (d *dummyProv) Name() string { return "Dummy" }
func (d *dummyProv) Capabilities() provider.Capabilities {
	return provider.Capabilities{CanSearch: true}
}
func (d *dummyProv) MatchesURL(_ string) bool { return false }
func (d *dummyProv) Search(_ context.Context, _ string) ([]domain.Series, error) {
	return []domain.Series{{ID: "s1", Title: "Series 1"}}, nil
}
func (d *dummyProv) Browse(_ context.Context, _ provider.BrowseOptions) ([]domain.Series, error) {
	return nil, nil
}
func (d *dummyProv) GetTags(_ context.Context) ([]domain.Tag, error) { return nil, nil }
func (d *dummyProv) GetChapters(_ context.Context, _ domain.Series) ([]domain.Chapter, error) {
	return []domain.Chapter{{ID: "c1", Title: "Chapter 1"}}, nil
}
func (d *dummyProv) GetPages(_ context.Context, _ domain.Chapter) ([]domain.Page, error) {
	return nil, nil
}

func TestTUI_QueueWorkflow(t *testing.T) {
	reg := provider.NewRegistry()
	_ = reg.Register(&dummyProv{})

	dl := downloader.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := tui.NewModel(reg, dl, ctx, cancel)

	// Open dummy provider
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	mod := updated.(*tui.Model)

	// Search
	updated, _ = mod.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	mod = updated.(*tui.Model)

	// Press 'Q' from anywhere opens Queue screen
	updated, _ = mod.Update(tea.KeyPressMsg{Code: 'Q', Text: "Q"})
	mod = updated.(*tui.Model)

	viewStr := mod.View().Content
	if viewStr == "" {
		t.Errorf("expected view output, got empty")
	}

	// Press 'f' toggles filter
	updated, _ = mod.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	mod = updated.(*tui.Model)

	// Press 'Esc' returns from Queue screen
	_, _ = mod.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
}

func TestTUI_QueueNavigationAndPersistence(t *testing.T) {
	reg := provider.NewRegistry()
	prov := &dummyProv{}
	_ = reg.Register(prov)

	dl := downloader.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tmpCache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tmpCache)

	m := tui.NewModel(reg, dl, ctx, cancel)

	// Dump queue with nothing -> should succeed cleanly
	if err := m.DumpQueue(); err != nil {
		t.Fatalf("DumpQueue failed: %v", err)
	}

	// Open queue screen and test g / G navigation
	updated, _ := m.Update(tea.KeyPressMsg{Code: 'Q', Text: "Q"})
	mod := updated.(*tui.Model)

	// Jump to top 'g' and bottom 'G'
	updated, _ = mod.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	mod = updated.(*tui.Model)

	_, _ = mod.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
}

func TestTUI_SearchVimMode(t *testing.T) {
	reg := provider.NewRegistry()
	_ = reg.Register(&dummyProv{})

	dl := downloader.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := tui.NewModel(reg, dl, ctx, cancel)

	// 1. Enter provider screen -> enter search screen
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	mod := updated.(*tui.Model)

	// In search screen, starts in Normal mode
	viewNormal := mod.View().Content
	if !strings.Contains(viewNormal, "[NORMAL]") {
		t.Errorf("expected [NORMAL] mode indicator in view, got: %s", viewNormal)
	}

	// 2. Press 'i' to enter Insert mode
	updated, _ = mod.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	mod = updated.(*tui.Model)

	viewInsert := mod.View().Content
	if !strings.Contains(viewInsert, "[INSERT]") {
		t.Errorf("expected [INSERT] mode indicator in view, got: %s", viewInsert)
	}

	// 3. Type letters including 'j', 'Q', 'q' in Insert mode -> they should not trigger shortcuts
	for _, r := range []rune{'j', 'u', 'j', 'u', 't', 's', 'u', 'Q', 'q'} {
		updated, _ = mod.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		mod = updated.(*tui.Model)
	}

	viewWithQuery := mod.View().Content
	if !strings.Contains(viewWithQuery, "jujutsuQq") {
		t.Errorf("expected query text to contain 'jujutsuQq', got: %s", viewWithQuery)
	}

	// 4. Press 'Esc' to exit Insert mode back to Normal mode
	updated, _ = mod.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	mod = updated.(*tui.Model)

	viewBackToNormal := mod.View().Content
	if !strings.Contains(viewBackToNormal, "[NORMAL]") {
		t.Errorf("expected [NORMAL] mode after Esc, got: %s", viewBackToNormal)
	}

	// 5. Press 'I' (capital I) -> clears query and enters Insert mode
	updated, _ = mod.Update(tea.KeyPressMsg{Code: 'I', Text: "I"})
	mod = updated.(*tui.Model)

	viewClearedInsert := mod.View().Content
	if !strings.Contains(viewClearedInsert, "[INSERT]") {
		t.Errorf("expected [INSERT] mode after capital I, got: %s", viewClearedInsert)
	}
	if strings.Contains(viewClearedInsert, "jujutsuQq") {
		t.Errorf("expected previous query to be cleared, but found it in view: %s", viewClearedInsert)
	}

	// 6. Press 'Esc' to exit Insert mode
	updated, _ = mod.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	mod = updated.(*tui.Model)

	// 7. Additional 'Esc' returns to provider select screen
	updated, _ = mod.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	mod = updated.(*tui.Model)

	viewProviders := mod.View().Content
	if !strings.Contains(viewProviders, "Select provider(s)") {
		t.Errorf("expected provider selection screen after second Esc, got: %s", viewProviders)
	}
}

// recordingProv records the BrowseOptions it receives so tests can assert on the
// filters the TUI forwards to the provider.
type recordingProv struct {
	caps       provider.Capabilities
	tags       []domain.Tag
	chapters   []domain.Chapter
	lastBrowse provider.BrowseOptions
}

func (r *recordingProv) ID() string   { return "recording" }
func (r *recordingProv) Name() string { return "Recording" }
func (r *recordingProv) Capabilities() provider.Capabilities {
	return r.caps
}
func (r *recordingProv) MatchesURL(_ string) bool { return false }
func (r *recordingProv) Search(_ context.Context, _ string) ([]domain.Series, error) {
	return nil, nil
}
func (r *recordingProv) Browse(_ context.Context, opts provider.BrowseOptions) ([]domain.Series, error) {
	r.lastBrowse = opts
	return []domain.Series{{ID: "s1", Title: "Series 1"}}, nil
}
func (r *recordingProv) GetTags(_ context.Context) ([]domain.Tag, error) { return r.tags, nil }
func (r *recordingProv) GetChapters(_ context.Context, _ domain.Series) ([]domain.Chapter, error) {
	return r.chapters, nil
}
func (r *recordingProv) GetPages(_ context.Context, _ domain.Chapter) ([]domain.Page, error) {
	return nil, nil
}

// newBrowseModel opens the single registered provider and switches to its Browse tab.
func newBrowseModel(t *testing.T, prov provider.Provider) *tui.Model {
	t.Helper()

	reg := provider.NewRegistry()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	m := tui.NewModel(reg, downloader.New(nil), ctx, cancel)

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	mod := updated.(*tui.Model)

	updated, _ = mod.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	return updated.(*tui.Model)
}

func pressRune(mod *tui.Model, r rune) (*tui.Model, tea.Cmd) {
	updated, cmd := mod.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	return updated.(*tui.Model), cmd
}

func updateMsg(mod *tui.Model, msg tea.Msg) (*tui.Model, tea.Cmd) {
	updated, cmd := mod.Update(msg)
	return updated.(*tui.Model), cmd
}

// runCmd executes a command and feeds its message back into Update, which is what
// the bubbletea runtime would do.
func runCmd(t *testing.T, mod *tui.Model, cmd tea.Cmd) *tui.Model {
	t.Helper()
	if cmd == nil {
		t.Fatalf("expected a command, got nil")
	}
	msg := cmd()
	updated, _ := mod.Update(msg)
	return updated.(*tui.Model)
}

func TestTUI_BrowseSortCyclesProviderSorts(t *testing.T) {
	prov := &recordingProv{caps: provider.Capabilities{
		CanSearch:      true,
		CanBrowse:      true,
		SupportedSorts: []domain.SortOrder{domain.SortPopular, domain.SortRecent, domain.SortRating},
	}}
	mod := newBrowseModel(t, prov)

	var got []domain.SortOrder
	for i := 0; i < 4; i++ {
		var cmd tea.Cmd
		mod, cmd = pressRune(mod, 's')
		mod = runCmd(t, mod, cmd)
		got = append(got, prov.lastBrowse.Sort)
	}

	want := []domain.SortOrder{domain.SortRecent, domain.SortRating, domain.SortPopular, domain.SortRecent}
	if len(got) != len(want) {
		t.Fatalf("expected %d sort values, got %v", len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sort cycle = %v, want %v", got, want)
		}
	}
}

func TestTUI_BrowseSortCyclesFallbackWhenProviderDeclaresNoSorts(t *testing.T) {
	prov := &recordingProv{caps: provider.Capabilities{CanSearch: true, CanBrowse: true}}
	mod := newBrowseModel(t, prov)

	var got []domain.SortOrder
	for i := 0; i < 3; i++ {
		var cmd tea.Cmd
		mod, cmd = pressRune(mod, 's')
		mod = runCmd(t, mod, cmd)
		got = append(got, prov.lastBrowse.Sort)
	}

	want := []domain.SortOrder{domain.SortRecent, domain.SortPopular, domain.SortRecent}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("fallback sort cycle = %v, want %v", got, want)
		}
	}
}

func TestTUI_TagPickerSelectsAndClearsFilter(t *testing.T) {
	prov := &recordingProv{
		caps: provider.Capabilities{
			CanSearch:      true,
			CanBrowse:      true,
			HasTags:        true,
			SupportedSorts: []domain.SortOrder{domain.SortPopular, domain.SortRecent},
		},
		tags: []domain.Tag{{ID: "action", Label: "Action"}, {ID: "fantasy", Label: "Fantasy"}},
	}
	mod := newBrowseModel(t, prov)

	// 't' fetches the tag list, whose result opens the picker.
	mod, cmd := pressRune(mod, 't')
	mod = runCmd(t, mod, cmd)
	if view := mod.View().Content; !strings.Contains(view, "Select a tag") {
		t.Fatalf("expected tag picker after fetch, got: %s", view)
	}

	// Esc closes the overlay instead of navigating back a screen.
	mod, _ = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeyEscape})
	view := mod.View().Content
	if strings.Contains(view, "Select a tag") {
		t.Errorf("expected picker closed after Esc, got: %s", view)
	}
	if !strings.Contains(view, "Sort:") {
		t.Errorf("expected to stay on the Browse tab after Esc, got: %s", view)
	}

	// Reopen from the cache, move to the second tag and filter by it.
	mod, cmd = pressRune(mod, 't')
	if cmd != nil {
		t.Fatalf("expected cached tags, got a fetch command")
	}
	mod, _ = pressRune(mod, 'j')
	mod, cmd = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeyEnter})
	mod = runCmd(t, mod, cmd)

	if prov.lastBrowse.Tag == nil || prov.lastBrowse.Tag.ID != "fantasy" {
		t.Fatalf("expected tag filter fantasy, got %+v", prov.lastBrowse.Tag)
	}
	view = mod.View().Content
	if strings.Contains(view, "Select a tag") {
		t.Errorf("expected picker closed after selection, got: %s", view)
	}
	if !strings.Contains(view, "Tag: Fantasy") {
		t.Errorf("expected header to show active tag, got: %s", view)
	}

	// 'a' clears the filter and reloads the unfiltered catalog.
	mod, cmd = pressRune(mod, 'a')
	mod = runCmd(t, mod, cmd)
	if prov.lastBrowse.Tag != nil {
		t.Errorf("expected cleared tag filter, got %+v", prov.lastBrowse.Tag)
	}
	if view := mod.View().Content; !strings.Contains(view, "Tag: all") {
		t.Errorf("expected header to show all genres, got: %s", view)
	}
}

func TestTUI_BrowseCommandForwardsActiveTag(t *testing.T) {
	prov := &recordingProv{
		caps: provider.Capabilities{
			CanSearch:      true,
			CanBrowse:      true,
			HasTags:        true,
			SupportedSorts: []domain.SortOrder{domain.SortPopular, domain.SortRecent, domain.SortRating},
		},
		tags: []domain.Tag{{ID: "action", Label: "Action"}, {ID: "fantasy", Label: "Fantasy"}},
	}
	mod := newBrowseModel(t, prov)

	mod, cmd := pressRune(mod, 't')
	mod = runCmd(t, mod, cmd)
	mod, _ = pressRune(mod, 'j')
	mod, cmd = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeyEnter})
	mod = runCmd(t, mod, cmd)

	if prov.lastBrowse.Tag == nil || prov.lastBrowse.Tag.ID != "fantasy" {
		t.Fatalf("selecting a tag should forward it to Browse, got %+v", prov.lastBrowse.Tag)
	}

	// Cycling the sort keeps the tag filter applied.
	mod, cmd = pressRune(mod, 's')
	_ = runCmd(t, mod, cmd)
	if prov.lastBrowse.Tag == nil || prov.lastBrowse.Tag.ID != "fantasy" {
		t.Errorf("sort cycling should keep the tag filter, got %+v", prov.lastBrowse.Tag)
	}
	if prov.lastBrowse.Sort != domain.SortRecent {
		t.Errorf("expected sort recent after cycling from popular, got %s", prov.lastBrowse.Sort)
	}
}

func TestTUI_SelectModeStartsOnProviderScreen(t *testing.T) {
	reg := provider.NewRegistry()
	_ = reg.Register(&dummyProv{})

	dl := downloader.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A preselected id must be checked, and the caller's query must not skip the
	// provider screen even though it is supplied up front.
	m := tui.NewSelectModel(reg, dl, ctx, cancel, "Series 1", []string{"dummy"})

	view := m.View().Content
	if !strings.Contains(view, "Select provider(s)") {
		t.Fatalf("select mode should open on the provider screen, got:\n%s", view)
	}
	if !strings.Contains(view, "[x]") {
		t.Fatalf("expected preselected provider to be checked, got:\n%s", view)
	}
}

func TestTUI_SelectModeEscReturnsToProvidersInsteadOfQuitting(t *testing.T) {
	reg := provider.NewRegistry()
	_ = reg.Register(&dummyProv{})

	dl := downloader.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := tui.NewSelectModel(reg, dl, ctx, cancel, "", []string{"dummy"})

	// Providers -> search (no query, so nothing is dispatched).
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	mod := updated.(*tui.Model)
	if strings.Contains(mod.View().Content, "Select provider(s)") {
		t.Fatalf("expected to leave the provider screen on enter")
	}

	// Esc must step back to the provider screen, not quit select mode.
	updated, cmd := mod.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	mod = updated.(*tui.Model)
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatalf("esc from the search screen must go back to providers, not quit")
		}
	}
	if !strings.Contains(mod.View().Content, "Select provider(s)") {
		t.Fatalf("expected provider screen after esc, got:\n%s", mod.View().Content)
	}
}

func TestSelectedSeriesInfoJSONCarriesProviderSet(t *testing.T) {
	info := tui.SelectedSeriesInfo{
		Title:     "Chainsaw Man",
		URL:       "https://weebcentral.com/series/01J",
		Provider:  "Weeb Central",
		Providers: []string{"weebcentral", "webtoons"},
	}

	data, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"title"`, `"url"`, `"provider"`, `"providers"`, `"weebcentral"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("expected %s in %s", want, data)
		}
	}

	// Dewey relies on the field being optional for older binaries.
	var bare tui.SelectedSeriesInfo
	if err := json.Unmarshal([]byte(`{"title":"x","url":"u"}`), &bare); err != nil {
		t.Fatalf("unmarshal without providers: %v", err)
	}
	if len(bare.Providers) != 0 {
		t.Fatalf("expected empty providers, got %v", bare.Providers)
	}
}

func TestTUI_QueueRespectsProviderMaxConcurrentDownloads(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	prov := &recordingProv{
		caps: provider.Capabilities{
			CanSearch:              true,
			CanBrowse:              true,
			Media:                  domain.MediaText,
			MaxConcurrentDownloads: 1,
		},
		chapters: []domain.Chapter{
			{ID: "c1", Title: "Chapter 1"},
			{ID: "c2", Title: "Chapter 2"},
			{ID: "c3", Title: "Chapter 3"},
		},
	}

	reg := provider.NewRegistry()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := tui.NewModel(reg, downloader.New(nil), ctx, cancel)
	// Open provider -> switch to Browse tab -> load series.
	mod, _ := updateMsg(&m, tea.KeyPressMsg{Code: tea.KeyEnter})
	mod, cmd := pressRune(mod, 'l')
	mod = runCmd(t, mod, cmd)
	// Open first series -> load chapters.
	mod, cmd = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeyEnter})
	mod = runCmd(t, mod, cmd)
	// Select all chapters and queue downloads.
	mod, _ = pressRune(mod, 'a')
	mod, _ = pressRune(mod, 'd')
	// Switch to Queue screen and inspect counts without executing download cmds.
	mod, _ = pressRune(mod, 'Q')

	view := mod.View().Content
	if !strings.Contains(view, "2 queued") || !strings.Contains(view, "1 downloading") {
		t.Fatalf("expected 1 downloading and 2 queued for single-worker provider, got:\n%s", view)
	}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// findRenderedCoords locates the first display-column (x) and line (y) of needle
// in the ANSI-stripped rendered view so touch tests verify real screen geometry.
func findRenderedCoords(t *testing.T, view string, needle string) (int, int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	for y, raw := range lines {
		plain := ansiRe.ReplaceAllString(raw, "")
		if idx := strings.Index(plain, needle); idx >= 0 {
			x := lipgloss.Width(plain[:idx]) + 1
			return x, y
		}
	}
	t.Fatalf("could not find %q in rendered view:\n%s", needle, ansiRe.ReplaceAllString(view, ""))
	return 0, 0
}

func tap(mod *tui.Model, x, y int) (*tui.Model, tea.Cmd) {
	return updateMsg(mod, tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
}

func TestTUI_SpaceBarTogglesProvidersAndChapters(t *testing.T) {
	prov := &recordingProv{
		caps: provider.Capabilities{CanSearch: true, CanBrowse: true},
		chapters: []domain.Chapter{
			{ID: "c1", Title: "Chapter 1"},
			{ID: "c2", Title: "Chapter 2"},
		},
	}
	reg := provider.NewRegistry()
	_ = reg.Register(prov)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := tui.NewModel(reg, downloader.New(nil), ctx, cancel)
	mod := &m

	// Initially unchecked; pressing Bubbletea v2 space key checks it.
	if strings.Contains(mod.View().Content, "[x]") {
		t.Fatalf("expected provider initially unchecked")
	}
	mod, _ = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !strings.Contains(mod.View().Content, "[x]") {
		t.Fatalf("expected space bar to check provider, got:\n%s", mod.View().Content)
	}
	// Pressing space again unchecks it.
	mod, _ = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if strings.Contains(mod.View().Content, "[x]") {
		t.Fatalf("expected second space bar to uncheck provider, got:\n%s", mod.View().Content)
	}

	// Open provider -> browse -> open series -> chapters.
	mod, _ = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeyEnter})
	mod, cmd := pressRune(mod, 'l')
	mod = runCmd(t, mod, cmd)
	mod, cmd = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeyEnter})
	mod = runCmd(t, mod, cmd)

	// Space bar toggles chapter selection.
	mod, _ = updateMsg(mod, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if !strings.Contains(mod.View().Content, "[x]") {
		t.Fatalf("expected space bar to toggle chapter selection, got:\n%s", mod.View().Content)
	}
}

func TestTUI_TouchAllWindows(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	prov := &recordingProv{
		caps: provider.Capabilities{
			CanSearch:      true,
			CanBrowse:      true,
			HasTags:        true,
			SupportedSorts: []domain.SortOrder{domain.SortPopular, domain.SortRecent},
		},
		tags: []domain.Tag{
			{ID: "action", Label: "Action"},
			{ID: "fantasy", Label: "Fantasy"},
		},
		chapters: []domain.Chapter{
			{ID: "c1", Title: "Chapter 1"},
			{ID: "c2", Title: "Chapter 2"},
		},
	}

	reg := provider.NewRegistry()
	_ = reg.Register(prov)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Exercise both compact (mobile/tablet) and wide (desktop/landscape) layouts.
	for _, size := range []struct {
		name string
		w, h int
	}{
		{"compact", 80, 32},
		{"desktop", 120, 36},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := tui.NewModel(reg, downloader.New(nil), ctx, cancel)
			mod, _ := updateMsg(&m, tea.WindowSizeMsg{Width: size.w, Height: size.h})

			// 1. Providers window: single tap toggles provider checkbox.
			view := mod.View().Content
			px, py := findRenderedCoords(t, view, "Recording (recording)")
			mod, _ = tap(mod, px, py)
			if !strings.Contains(mod.View().Content, "[x]") {
				t.Fatalf("expected single tap on provider to check it, got:\n%s", mod.View().Content)
			}

			// Tap [ ⏎ Open ] on providers touch bar -> enters Search screen.
			ox, oy := findRenderedCoords(t, mod.View().Content, "Open")
			mod, _ = tap(mod, ox, oy)
			view = mod.View().Content
			if !strings.Contains(view, "[NORMAL]") {
				t.Fatalf("expected Search screen after tapping Open, got:\n%s", view)
			}

			// 2. Search window: tap Search input focuses [INSERT] mode.
			sx, sy := findRenderedCoords(t, view, "Search [NORMAL]")
			mod, _ = tap(mod, sx, sy)
			if !strings.Contains(mod.View().Content, "[INSERT]") {
				t.Fatalf("expected [INSERT] mode after tapping search bar, got:\n%s", mod.View().Content)
			}

			// Tap Browse tab -> switches to Browse screen and blurs search input.
			bx, by := findRenderedCoords(t, mod.View().Content, "2: Browse Catalog")
			mod, cmd := tap(mod, bx, by)
			mod = runCmd(t, mod, cmd)
			view = mod.View().Content
			if !strings.Contains(view, "Sort: popular") {
				t.Fatalf("expected Browse screen after tapping tab, got:\n%s", view)
			}

			// 3. Browse window: tap Sort cycles sort order.
			sortX, sortY := findRenderedCoords(t, view, "Sort: popular")
			mod, cmd = tap(mod, sortX, sortY)
			mod = runCmd(t, mod, cmd)
			view = mod.View().Content
			if !strings.Contains(view, "Sort: recent") {
				t.Fatalf("expected sort to cycle to recent on tap, got:\n%s", view)
			}

			// Tap Tags button -> opens Tag Picker overlay.
			tagBtnX, tagBtnY := findRenderedCoords(t, view, "Tags ]")
			mod, cmd = tap(mod, tagBtnX, tagBtnY)
			mod = runCmd(t, mod, cmd)
			view = mod.View().Content
			if !strings.Contains(view, "Select a tag") {
				t.Fatalf("expected tag picker after tapping Tags, got:\n%s", view)
			}

			// Tap Fantasy tag row -> applies tag filter and closes overlay.
			fx, fy := findRenderedCoords(t, view, "Fantasy")
			mod, cmd = tap(mod, fx, fy)
			mod = runCmd(t, mod, cmd)
			view = mod.View().Content
			if !strings.Contains(view, "Tag: Fantasy") {
				t.Fatalf("expected Tag: Fantasy after tapping tag row, got:\n%s", view)
			}

			// Tap Clear Tag button -> clears active tag.
			clearX, clearY := findRenderedCoords(t, view, "Clear Tag")
			mod, cmd = tap(mod, clearX, clearY)
			mod = runCmd(t, mod, cmd)
			view = mod.View().Content
			if !strings.Contains(view, "Tag: all") {
				t.Fatalf("expected Tag: all after tapping Clear Tag, got:\n%s", view)
			}

			// Tap Open button on Browse -> opens Chapters screen.
			openX, openY := findRenderedCoords(t, view, "Open ]")
			mod, cmd = tap(mod, openX, openY)
			mod = runCmd(t, mod, cmd)
			view = mod.View().Content
			if !strings.Contains(view, "Chapter 1") {
				t.Fatalf("expected Chapters screen after tapping Open, got:\n%s", view)
			}

			// 4. Chapters window: tap Chapter 2 row toggles it.
			c2x, c2y := findRenderedCoords(t, view, "Chapter 2")
			mod, _ = tap(mod, c2x, c2y)
			view = mod.View().Content
			if !strings.Contains(view, "[x]") {
				t.Fatalf("expected Chapter 2 checked after tap, got:\n%s", view)
			}

			// Tap Download button -> queues chapter, then tap Queue button -> opens Queue screen.
			dlX, dlY := findRenderedCoords(t, view, "Download ]")
			mod, _ = tap(mod, dlX, dlY)
			qBtnX, qBtnY := findRenderedCoords(t, mod.View().Content, "Queue ]")
			mod, _ = tap(mod, qBtnX, qBtnY)
			view = mod.View().Content
			if !strings.Contains(view, "Download Queue") {
				t.Fatalf("expected Queue screen after tapping Queue, got:\n%s", view)
			}

			// 5. Queue window: tap queued chapter row (below series header) selects it, tap Filter toggles filter, tap Back returns.
			qRowX, qRowY := findRenderedCoords(t, view, "Chapter 2")
			mod, _ = tap(mod, qRowX, qRowY)

			filtX, filtY := findRenderedCoords(t, mod.View().Content, "Filter")
			mod, _ = tap(mod, filtX, filtY)
			if !strings.Contains(mod.View().Content, "Hiding Completed") {
				t.Fatalf("expected Hiding Completed after tapping Filter, got:\n%s", mod.View().Content)
			}

			backX, backY := findRenderedCoords(t, mod.View().Content, "Back ]")
			mod, _ = tap(mod, backX, backY)
			if !strings.Contains(mod.View().Content, "Series: Series 1") {
				t.Fatalf("expected Chapters screen after tapping Back from Queue, got:\n%s", mod.View().Content)
			}
		})
	}
}
