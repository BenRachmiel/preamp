package api

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGetCoverArtRebuildsResizedAfterReplace(t *testing.T) {
	srv := testServer(t)
	seedDataWithRealCover(t, srv)
	const url = "/rest/getCoverArt?id=alb1&size=50"
	get(t, srv, url)

	// Age the thumbnail, as if the cover had been replaced after it was made.
	resized := filepath.Join(srv.cfg.CoverArtDir, "alb1_50.jpg")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(resized, past, past); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	w := get(t, srv, url)
	info, err := os.Stat(resized)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !info.ModTime().After(past) {
		t.Error("stale thumbnail was served again")
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=3600" {
		t.Errorf("Cache-Control = %q; a replaced cover must reach clients", got)
	}
}
