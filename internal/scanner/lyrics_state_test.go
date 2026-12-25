package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanRecordsLyricsState(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]testFrame{
		"sylt.mp3":         {art(8 << 10), sylt(1000, "hello")},
		"lrc.mp3":          {uslt("[00:01.00] hello")},
		"both.mp3":         {uslt("hello"), sylt(1000, "hello")},
		"plain.mp3":        {uslt("hello\nworld")},
		"blank.mp3":        {uslt(" \n")},
		"none.mp3":         nil,
		"instrumental.mp3": {uslt("[Instrumental]")},
	}
	for name, frames := range files {
		frames = append(frames, testFrame{id: "TIT2", data: []byte("\x03" + name)})
		writeFile(t, filepath.Join(dir, name), buildFrames(3, frames...))
	}
	writeFile(t, filepath.Join(dir, "untagged.mp3"), []byte("no tag"))
	writeFile(t, filepath.Join(dir, "other.flac"), []byte("not read for lyrics"))

	sc, database := setupScanner(t, dir)
	run(t, sc)
	state := func(name string) string {
		return query(t, database, `SELECT COALESCE(lyrics, 'unknown') FROM song WHERE path LIKE ?`, "%/"+name)
	}
	for name, want := range map[string]string{
		"sylt.mp3": "synced", "lrc.mp3": "synced", "both.mp3": "synced",
		"plain.mp3": "plain", "blank.mp3": "none", "none.mp3": "none",
		"instrumental.mp3": "instrumental", "untagged.mp3": "none", "other.flac": "unknown",
	} {
		if got := state(name); got != want {
			t.Errorf("%s: lyrics = %q, want %q", name, got, want)
		}
	}

	// Adding lyrics is picked up by the next scan.
	path := filepath.Join(dir, "none.mp3")
	if err := os.WriteFile(path, buildFrames(3, sylt(1000, "now timed")), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, sc)
	if got := state("none.mp3"); got != "synced" {
		t.Errorf("after adding lyrics: %q, want synced", got)
	}
}
