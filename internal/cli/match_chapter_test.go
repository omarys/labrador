package cli

import (
	"testing"

	"github.com/omarys/labrador/internal/domain"
)

func TestMatchChapterURL(t *testing.T) {
	if !matchChapterURL(
		"https://novelarchive.st/reader?novel=6ad33414999c6553f0721612&chapter=5",
		"https://novelarchive.st/reader?novel=6ad33414999c6553f0721612&chapter=5",
	) {
		t.Fatal("expected exact chapter URL to match")
	}

	if !matchChapterURL(
		"https://novelarchive.st/reader?novel=6ad33414999c6553f0721612&chapter=5",
		"https://novelarchive.cc/reader?novel=6ad33414999c6553f0721612&chapter=5",
	) {
		t.Fatal("expected domain-aliased chapter URL with identical path and query to match")
	}

	if matchChapterURL(
		"https://novelarchive.st/reader?novel=6ad33414999c6553f0721612&chapter=5",
		"https://novelarchive.st/novel?id=6ad33414999c6553f0721612",
	) {
		t.Fatal("series URL must not match a chapter URL")
	}
}

func TestMatchChapter_OrdinalIDFallbackForVolumeTitles(t *testing.T) {
	volNum := 1.005
	ch := domain.Chapter{
		ID:     "5",
		Title:  "V1C5",
		Number: &volNum,
	}

	if !matchChapter(ch, "5", 5.0, true) {
		t.Fatal("expected chapter with ordinal ID \"5\" and title \"V1C5\" to match target \"5\"")
	}
	if matchChapter(ch, "6", 6.0, true) {
		t.Fatal("expected chapter 5 not to match target \"6\"")
	}
}
