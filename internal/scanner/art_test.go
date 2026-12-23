package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

func TestScanPrefersNewCoverOverFolderArt(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "track.mp3"), []byte("not a real mp3"), 0o644)
	os.WriteFile(filepath.Join(dir, "folder.jpg"), []byte("old"), 0o644)

	sc, database := setupScanner(t, dir)
	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "cover.jpg"), []byte("new"), 0o644)
	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()
	var art string
	if err := sqlitex.ExecuteTransient(conn, `SELECT cover_art FROM album`, &sqlitex.ExecOptions{
		ResultFunc: func(st *sqlite.Stmt) error { art = st.ColumnText(0); return nil },
	}); err != nil {
		t.Fatalf("query: %v", err)
	}
	if art != filepath.Join(dir, "cover.jpg") {
		t.Errorf("cover_art = %q, want cover.jpg", art)
	}
}
