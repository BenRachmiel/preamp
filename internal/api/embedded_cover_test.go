package api

import (
	"bytes"
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"testing"

	"zombiezen.com/go/sqlite/sqlitex"
)

// An album without folder art points at a track with a picture in its tag.
func TestGetCoverArtFromTrack(t *testing.T) {
	srv := testServer(t)
	jpg := filepath.Join(t.TempDir(), "p.jpg")
	writeTestJPEG(t, jpg)
	picture, err := os.ReadFile(jpg)
	if err != nil {
		t.Fatal(err)
	}
	frame := append([]byte("\x00image/jpeg\x00\x03\x00"), picture...)
	n := len(frame) + 10
	tag := []byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}
	tag = append(tag, "APIC"...)
	tag = binary.BigEndian.AppendUint32(tag, uint32(len(frame)))
	tag = append(append(tag, 0, 0), frame...)
	track := filepath.Join(srv.cfg.MusicDir, "track.mp3")
	if err := os.WriteFile(track, append(tag, make([]byte, 64)...), 0o644); err != nil {
		t.Fatal(err)
	}
	seedData(t, srv)
	conn, put, err := srv.db.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	err = sqlitex.ExecuteTransient(conn, "UPDATE album SET cover_art = ? WHERE id = 'alb1'", &sqlitex.ExecOptions{Args: []any{track}})
	put()
	if err != nil {
		t.Fatal(err)
	}

	w := get(t, srv, "/rest/getCoverArt?id=al-alb1")
	if !bytes.Equal(w.Body.Bytes(), picture) || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("full size: %d bytes of %s, want the embedded JPEG", w.Body.Len(), w.Header().Get("Content-Type"))
	}
	w = get(t, srv, "/rest/getCoverArt?id=al-alb1&size=50")
	img, _, err := image.DecodeConfig(w.Body)
	if err != nil || img.Width != 50 {
		t.Errorf("resized: width = %d, err = %v, want 50", img.Width, err)
	}
}
