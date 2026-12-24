package scanner

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// tagWithPicture is an ID3v2.3 tag with an album artist and, if given, a picture.
func tagWithPicture(artist, album string, picture []byte) []byte {
	var frames []byte
	frame := func(id string, data []byte) {
		frames = append(frames, id...)
		frames = binary.BigEndian.AppendUint32(frames, uint32(len(data)))
		frames = append(append(frames, 0, 0), data...)
	}
	frame("TPE1", append([]byte{0}, artist...))
	frame("TALB", append([]byte{0}, album...))
	if picture != nil {
		frame("APIC", append([]byte("\x00image/png\x00\x03\x00"), picture...))
	}
	n := len(frames)
	return append([]byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}, frames...)
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func scanNow(t *testing.T, sc *Scanner) {
	t.Helper()
	if err := sc.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// coverOf returns the cover_art of the only row with the given name.
func coverOf(t *testing.T, database *db.DB, table, name string) (cover string) {
	t.Helper()
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	rows := 0
	if err := sqlitex.ExecuteTransient(conn, "SELECT cover_art FROM "+table+" WHERE name = ?", &sqlitex.ExecOptions{
		Args:       []any{name},
		ResultFunc: func(st *sqlite.Stmt) error { rows++; cover = st.ColumnText(0); return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("%d rows in %s named %q, want 1", rows, table, name)
	}
	return cover
}

func TestAlbumFallsBackToEmbeddedArt(t *testing.T) {
	dir := t.TempDir()
	track := filepath.Join(dir, "A", "B", "01.mp3")
	folder := filepath.Join(dir, "A", "B", "cover.jpg")
	writeFile(t, track, tagWithPicture("A", "B", testPNG(t)))
	writeFile(t, filepath.Join(dir, "A", "Bare", "01.mp3"), tagWithPicture("A", "Bare", nil))
	sc, database := setupScanner(t, dir)

	scanNow(t, sc)
	if got := coverOf(t, database, "album", "B"); got != track {
		t.Errorf("embedded only: cover = %q, want the track", got)
	}
	if got := coverOf(t, database, "album", "Bare"); got != "" {
		t.Errorf("no picture anywhere: cover = %q, want none", got)
	}

	writeFile(t, folder, []byte("img"))
	scanNow(t, sc)
	if got := coverOf(t, database, "album", "B"); got != folder {
		t.Errorf("with folder art: cover = %q, want cover.jpg", got)
	}

	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	scanNow(t, sc)
	if got := coverOf(t, database, "album", "B"); got != track {
		t.Errorf("folder art removed: cover = %q, want the track again", got)
	}

	// Retagged without the picture.
	writeFile(t, track, tagWithPicture("A", "B", nil))
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(track, later, later); err != nil {
		t.Fatal(err)
	}
	scanNow(t, sc)
	if got := coverOf(t, database, "album", "B"); got != "" {
		t.Errorf("picture removed from the track: cover = %q, want none", got)
	}
}
