package main

import (
	"os"
	"path/filepath"
	"testing"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseSearchWEB(t *testing.T) {
	vids, err := ParseSearchResponse(loadFixture(t, "search_web.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(vids) != 2 {
		t.Fatalf("want 2 videos, got %d: %+v", len(vids), vids)
	}
	v := vids[0]
	if v.ID != "jfKfPfyJRdk" || v.Title != "lofi hip hop radio - beats to relax/study to" {
		t.Errorf("bad first video: %+v", v)
	}
	if v.AuthorID != "UCSJ4gkVC6NrvII8umztf0Ow" {
		t.Errorf("authorId=%q", v.AuthorID)
	}
	if v.LengthSeconds != 0 && v.LengthSeconds < 0 {
		t.Errorf("length %d", v.LengthSeconds)
	}
	if v.Thumbnail == "" {
		t.Error("empty thumbnail")
	}
}

func TestParseSearchAndroidCompact(t *testing.T) {
	vids, err := ParseSearchResponse(loadFixture(t, "search_android.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(vids) != 1 {
		t.Fatalf("want 1, got %d", len(vids))
	}
	if vids[0].ID != "abc123XYZ-_" || vids[0].Title != "Compact Title" {
		t.Errorf("bad compact parse: %+v", vids[0])
	}
	if vids[0].LengthSeconds != 754 {
		t.Errorf("duration: want 754 got %d", vids[0].LengthSeconds)
	}
}

func TestParsePlayer(t *testing.T) {
	d, err := ParsePlayerResponse(loadFixture(t, "player_android.json"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Test Song" || d.Author != "Test Channel" || d.AuthorID != "UCtestchannel123" {
		t.Errorf("bad details: %+v", d.Video)
	}
	mux := d.BestMuxed()
	if mux == nil || mux.Itag != 18 || mux.URL == "" {
		t.Fatalf("muxed: %+v", mux)
	}
	if len(d.Adaptive) != 2 {
		t.Errorf("adaptive=%d", len(d.Adaptive))
	}
}

func TestParsePlayerUnplayable(t *testing.T) {
	_, err := ParsePlayerResponse([]byte(`{"playabilityStatus":{"status":"UNPLAYABLE","reason":"reload"},"videoDetails":{},"streamingData":{}}`))
	if err == nil {
		t.Fatal("expected error for UNPLAYABLE")
	}
}

func TestParseYTInitialData(t *testing.T) {
	html := []byte(`<html><script>var ytInitialData = {"contents":{"x":[{"videoRenderer":{"videoId":"vid12345678","title":{"runs":[{"text":"T"}]},"thumbnail":{"thumbnails":[{"url":"https://i.ytimg.com/t.jpg","width":120}]}}}]}};</script></html>`)
	raw, err := ParseYTInitialData(html)
	if err != nil {
		t.Fatal(err)
	}
	vids, err := ParseSearchResponse(raw)
	if err != nil || len(vids) != 1 || vids[0].ID != "vid12345678" {
		t.Fatalf("vids=%+v err=%v", vids, err)
	}
}

func TestParseCountAndDuration(t *testing.T) {
	if parseCount("1.2M views") != 1200000 {
		t.Error("1.2M")
	}
	if parseCount("34K views") != 34000 {
		t.Error("34K")
	}
	if parseDuration("12:34") != 754 || parseDuration("1:02:03") != 3723 {
		t.Error("duration")
	}
}
