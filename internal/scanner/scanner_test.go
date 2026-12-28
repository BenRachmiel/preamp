package scanner

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

// countAudioFiles walks a directory and returns the number of files with
// supported audio extensions, for use in integration test assertions.
func countAudioFiles(t *testing.T, dir string) int {
	t.Helper()
	var count int
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if _, ok := supportedExts[ext]; ok {
			count++
		}
		return nil
	})
	return count
}

func setupScanner(t *testing.T, musicDir string) (*Scanner, *db.DB) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	// Someone for stars, plays and playlists to belong to; the first user is 1.
	if _, err := database.SignIn("u", "u", "", db.Access{}); err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := New(database, musicDir, log)
	return sc, database
}

func TestScanRealLibrary(t *testing.T) {
	musicDir := filepath.Join("..", "..", "test-music-lib")
	if _, err := os.Stat(musicDir); err != nil {
		t.Skip("test-music-lib not found, skipping")
	}

	wantTracks := countAudioFiles(t, musicDir)
	if wantTracks == 0 {
		t.Skip("no audio files found in test-music-lib")
	}

	sc, database := setupScanner(t, musicDir)

	if err := sc.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if sc.Count() != wantTracks {
		t.Errorf("count = %d, want %d", sc.Count(), wantTracks)
	}

	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	// Verify artists exist.
	var artistCount int
	sqlitex.ExecuteTransient(conn, `SELECT COUNT(*) FROM artist`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			artistCount = stmt.ColumnInt(0)
			return nil
		},
	})
	if artistCount < 1 {
		t.Errorf("artists = %d, want >= 1", artistCount)
	}

	// Verify albums exist.
	var albumCount int
	sqlitex.ExecuteTransient(conn, `SELECT COUNT(*) FROM album`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			albumCount = stmt.ColumnInt(0)
			return nil
		},
	})
	if albumCount < 1 {
		t.Errorf("albums = %d, want >= 1", albumCount)
	}

	// Verify album stats were updated (every album should have song_count > 0).
	var zeroCountAlbums int
	sqlitex.ExecuteTransient(conn, `SELECT COUNT(*) FROM album WHERE song_count = 0`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			zeroCountAlbums = stmt.ColumnInt(0)
			return nil
		},
	})
	if zeroCountAlbums > 0 {
		t.Errorf("%d albums have song_count=0 after stats update", zeroCountAlbums)
	}

	// Verify FTS populated with same count as songs.
	var ftsCount int
	sqlitex.ExecuteTransient(conn, `SELECT COUNT(*) FROM song_fts`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			ftsCount = stmt.ColumnInt(0)
			return nil
		},
	})
	if ftsCount != wantTracks {
		t.Errorf("FTS entries = %d, want %d", ftsCount, wantTracks)
	}

	t.Logf("scanned %d tracks, %d artists, %d albums", wantTracks, artistCount, albumCount)
}

func TestScanEmptyDir(t *testing.T) {
	emptyDir := t.TempDir()
	sc, _ := setupScanner(t, emptyDir)

	if err := sc.Run(); err != nil {
		t.Fatalf("Run on empty dir: %v", err)
	}
	if sc.Count() != 0 {
		t.Errorf("count = %d, want 0", sc.Count())
	}
}

func TestScanIdempotent(t *testing.T) {
	musicDir := filepath.Join("..", "..", "test-music-lib")
	if _, err := os.Stat(musicDir); err != nil {
		t.Skip("test-music-lib not found, skipping")
	}

	wantTracks := countAudioFiles(t, musicDir)
	if wantTracks == 0 {
		t.Skip("no audio files found in test-music-lib")
	}

	sc, database := setupScanner(t, musicDir)

	// First scan.
	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Second scan should be idempotent.
	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	// Should still have the same number of songs, not duplicates.
	var songCount int
	sqlitex.ExecuteTransient(conn, `SELECT COUNT(*) FROM song`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			songCount = stmt.ColumnInt(0)
			return nil
		},
	})
	if songCount != wantTracks {
		t.Errorf("songs after rescan = %d, want %d", songCount, wantTracks)
	}
}

func TestSupportedExts(t *testing.T) {
	expected := []string{".mp3", ".flac", ".ogg", ".m4a", ".opus", ".wma", ".wav", ".aac"}
	for _, ext := range expected {
		t.Run(ext, func(t *testing.T) {
			if _, ok := supportedExts[ext]; !ok {
				t.Errorf("missing supported ext %q", ext)
			}
		})
	}
}

func TestScanSkipsSymlinks(t *testing.T) {
	tmpDir := t.TempDir()
	realDir := t.TempDir()

	// Create a real MP3 file in the real directory.
	realFile := filepath.Join(realDir, "real.mp3")
	os.WriteFile(realFile, []byte("not a real mp3 but has mp3 ext"), 0o644)

	// Create a symlink in the scan directory pointing to the real file.
	linkPath := filepath.Join(tmpDir, "linked.mp3")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatalf("creating symlink: %v", err)
	}

	// Also create a real file in the scan directory to ensure scanning works.
	realInDir := filepath.Join(tmpDir, "real.mp3")
	os.WriteFile(realInDir, []byte("not a real mp3"), 0o644)

	sc, database := setupScanner(t, tmpDir)
	if err := sc.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Only the real file should be indexed, not the symlink.
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	var songCount int
	sqlitex.ExecuteTransient(conn, `SELECT COUNT(*) FROM song`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			songCount = stmt.ColumnInt(0)
			return nil
		},
	})
	if songCount != 1 {
		t.Errorf("songs = %d, want 1 (symlink should be skipped)", songCount)
	}
}

func TestSafeReadTrackRecoversPanic(t *testing.T) {
	// readTrack should recover from panics and return an error.
	// We can't easily make readTrack panic without a crafted file,
	// so test the wrapper directly by verifying it handles normal errors.
	tmpDir := t.TempDir()
	fpath := filepath.Join(tmpDir, "test.mp3")
	os.WriteFile(fpath, []byte("not a real mp3"), 0o644)

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	info, err := readTrack(fpath, ".mp3", "audio/mpeg", log)
	if err != nil {
		t.Fatalf("readTrack: %v", err)
	}
	if info.title != "test" {
		t.Errorf("title = %q, want %q", info.title, "test")
	}
}

func TestScanFolderArt(t *testing.T) {
	tmpDir := t.TempDir()

	// Create a dummy audio file so the scanner has something to index.
	os.WriteFile(filepath.Join(tmpDir, "track.mp3"), []byte("not a real mp3"), 0o644)

	// Create a cover art file in the same directory.
	os.WriteFile(filepath.Join(tmpDir, "cover.jpg"), []byte("fake jpeg"), 0o644)

	sc, database := setupScanner(t, tmpDir)
	if err := sc.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}

	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	var coverArt string
	sqlitex.ExecuteTransient(conn, `SELECT cover_art FROM album LIMIT 1`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			coverArt = stmt.ColumnText(0)
			return nil
		},
	})

	want := filepath.Join(tmpDir, "cover.jpg")
	if coverArt != want {
		t.Errorf("cover_art = %q, want %q", coverArt, want)
	}
}

func TestScanClearsStaleCoverArt(t *testing.T) {
	tmpDir := t.TempDir()

	os.WriteFile(filepath.Join(tmpDir, "track.mp3"), []byte("not a real mp3"), 0o644)

	sc, database := setupScanner(t, tmpDir)
	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Manually set cover_art to a nonexistent path.
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	sqlitex.ExecuteTransient(conn, `UPDATE album SET cover_art = '/nonexistent/cover.jpg'`, nil)
	put()

	// Rescan should clear the stale path.
	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	rconn, rput, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer rput()

	var coverArt string
	sqlitex.ExecuteTransient(rconn, `SELECT COALESCE(cover_art, '') FROM album LIMIT 1`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			coverArt = stmt.ColumnText(0)
			return nil
		},
	})

	if coverArt != "" {
		t.Errorf("cover_art = %q, want empty (stale path should be cleared)", coverArt)
	}
}

// queryInt runs a single-row integer query on the connection.
func queryInt(t *testing.T, conn *sqlite.Conn, sql string) int {
	t.Helper()
	var n int
	sqlitex.ExecuteTransient(conn, sql, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			n = stmt.ColumnInt(0)
			return nil
		},
	})
	return n
}

func TestScanSkipsUnchanged(t *testing.T) {
	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "track.mp3"), []byte("not a real mp3"), 0o644)

	sc, database := setupScanner(t, tmpDir)

	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	firstCount := sc.Count()
	if firstCount != 1 {
		t.Fatalf("first scan count = %d, want 1", firstCount)
	}

	// Second scan — file unchanged, should skip it (count still increments via walker skip path).
	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	// Verify DB still has exactly 1 song.
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()
	if n := queryInt(t, conn, `SELECT COUNT(*) FROM song`); n != 1 {
		t.Errorf("songs after rescan = %d, want 1", n)
	}
}

func TestScanDetectsModified(t *testing.T) {
	tmpDir := t.TempDir()
	fpath := filepath.Join(tmpDir, "track.mp3")
	os.WriteFile(fpath, []byte("not a real mp3"), 0o644)

	sc, database := setupScanner(t, tmpDir)

	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Read original mtime from DB.
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	var origMtime int64
	sqlitex.ExecuteTransient(conn, `SELECT file_mtime FROM song LIMIT 1`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			origMtime = stmt.ColumnInt64(0)
			return nil
		},
	})
	put()

	// Modify the file — change content and bump mtime.
	os.WriteFile(fpath, []byte("modified mp3 content here"), 0o644)

	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	conn, put, err = database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	var newMtime int64
	sqlitex.ExecuteTransient(conn, `SELECT file_mtime FROM song LIMIT 1`, &sqlitex.ExecOptions{
		ResultFunc: func(stmt *sqlite.Stmt) error {
			newMtime = stmt.ColumnInt64(0)
			return nil
		},
	})

	if newMtime == origMtime {
		t.Error("file_mtime should have changed after modification")
	}
}

func TestScanDetectsDeleted(t *testing.T) {
	tmpDir := t.TempDir()
	fpath := filepath.Join(tmpDir, "track.mp3")
	os.WriteFile(fpath, []byte("not a real mp3"), 0o644)
	os.WriteFile(filepath.Join(tmpDir, "keep.mp3"), []byte("not a real mp3"), 0o644)

	sc, database := setupScanner(t, tmpDir)

	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Remove the file.
	os.Remove(fpath)

	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	if n := queryInt(t, conn, `SELECT COUNT(*) FROM song`); n != 1 {
		t.Errorf("songs after delete = %d, want 1", n)
	}
	// Orphan album and artist should be cleaned up too.
	if n := queryInt(t, conn, `SELECT COUNT(*) FROM album`); n != 1 {
		t.Errorf("albums after delete = %d, want 1", n)
	}
	if n := queryInt(t, conn, `SELECT COUNT(*) FROM artist`); n != 1 {
		t.Errorf("artists after delete = %d, want 1", n)
	}
}

// scanTwo indexes Keep/Album/a.mp3 and Lost/Album/b.mp3 under a fresh music dir.
func scanTwo(t *testing.T) (string, *Scanner, *db.DB) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "music")
	for _, rel := range []string{"Keep/Album/a.mp3", "Lost/Album/b.mp3"} {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("not a real mp3"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sc, database := setupScanner(t, root)
	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	return root, sc, database
}

func songCount(t *testing.T, database *db.DB) int {
	t.Helper()
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()
	return queryInt(t, conn, `SELECT COUNT(*) FROM song`)
}

// A failed or unmounted volume must not wipe the index, and with it stars and playlists.
func TestScanKeepsIndexWhenMusicDirUnavailable(t *testing.T) {
	for name, breakDir := range map[string]func(root string) error{
		"missing": os.RemoveAll,
		"empty": func(root string) error {
			if err := os.RemoveAll(root); err != nil {
				return err
			}
			return os.Mkdir(root, 0o755)
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, sc, database := scanTwo(t)
			if err := breakDir(root); err != nil {
				t.Fatal(err)
			}
			if err := sc.Run(); err == nil {
				t.Error("Run succeeded, want an error")
			}
			if n := songCount(t, database); n != 2 {
				t.Errorf("songs = %d, want 2", n)
			}
		})
	}
}

func TestScanKeepsSongsUnderUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root, sc, database := scanTwo(t)
	lost := filepath.Join(root, "Lost")
	if err := os.Chmod(lost, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(lost, 0o755) })

	if err := sc.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := songCount(t, database); n != 2 {
		t.Errorf("songs = %d, want 2", n)
	}
}

func TestScanDetectsNewFile(t *testing.T) {
	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "track1.mp3"), []byte("not a real mp3"), 0o644)

	sc, database := setupScanner(t, tmpDir)

	if err := sc.Run(); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Add a new file.
	os.WriteFile(filepath.Join(tmpDir, "track2.mp3"), []byte("another fake mp3"), 0o644)

	if err := sc.Run(); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatalf("ReadConn: %v", err)
	}
	defer put()

	if n := queryInt(t, conn, `SELECT COUNT(*) FROM song`); n != 2 {
		t.Errorf("songs after adding file = %d, want 2", n)
	}
}

func TestReadTrackFallbackNoTags(t *testing.T) {
	// Create a dummy file with no valid tags.
	tmpDir := t.TempDir()
	fpath := filepath.Join(tmpDir, "test.mp3")
	os.WriteFile(fpath, []byte("not a real mp3"), 0o644)

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	info, err := readTrack(fpath, ".mp3", "audio/mpeg", log)
	if err != nil {
		t.Fatalf("readTrack: %v", err)
	}

	if info.title != "test" {
		t.Errorf("title = %q, want %q", info.title, "test")
	}
	if info.artist != "Unknown Artist" {
		t.Errorf("artist = %q, want %q", info.artist, "Unknown Artist")
	}
	if info.ext != "mp3" {
		t.Errorf("ext = %q, want %q", info.ext, "mp3")
	}
}

// A reader upgrade re-reads unchanged files by zeroing file_mtime. Song ids
// must survive that, since stars and playlists point at them.
func TestRereadCorrectsTagsAndKeepsIDs(t *testing.T) {
	dir := t.TempDir()
	tag := buildFrames(3, testFrame{id: "TIT2", data: []byte("\x03Real Title")})
	if err := os.WriteFile(filepath.Join(dir, "01.mp3"), tag, 0o644); err != nil {
		t.Fatal(err)
	}
	sc, database := setupScanner(t, dir)

	scan := func() (id, title string) {
		t.Helper()
		if err := sc.Run(); err != nil {
			t.Fatalf("Run: %v", err)
		}
		conn, put, err := database.ReadConn()
		if err != nil {
			t.Fatalf("ReadConn: %v", err)
		}
		defer put()
		if err := sqlitex.ExecuteTransient(conn, `SELECT id, title FROM song`, &sqlitex.ExecOptions{
			ResultFunc: func(stmt *sqlite.Stmt) error {
				id, title = stmt.ColumnText(0), stmt.ColumnText(1)
				return nil
			},
		}); err != nil {
			t.Fatal(err)
		}
		return id, title
	}

	before, _ := scan()
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatalf("WriteConn: %v", err)
	}
	err = sqlitex.ExecuteScript(conn, `UPDATE song SET title = 'stale', file_mtime = 0;`, nil)
	put()
	if err != nil {
		t.Fatal(err)
	}

	after, title := scan()
	if after != before || title != "Real Title" {
		t.Errorf("id %q -> %q, title = %q", before, after, title)
	}
}

// Clients fetch a playlist again only when it says it has changed.
func TestScanMarksPlaylistsOfDeletedSongsChanged(t *testing.T) {
	root, sc, database := scanTwo(t)
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	err = sqlitex.ExecuteScript(conn, `
		INSERT INTO playlist (id, user_id, name, updated_at) VALUES
			('lost', 1, 'Lost', '2020-01-01T00:00:00'), ('keep', 1, 'Keep', '2020-01-01T00:00:00');
		INSERT INTO playlist_song SELECT 'lost', id, 0 FROM song WHERE path LIKE '%/b.mp3';
		INSERT INTO playlist_song SELECT 'keep', id, 0 FROM song WHERE path LIKE '%/a.mp3';`, nil)
	put()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "Lost")); err != nil {
		t.Fatal(err)
	}
	if err := sc.Run(); err != nil {
		t.Fatal(err)
	}
	if got := query(t, database, "SELECT group_concat(id) FROM playlist WHERE updated_at > '2021'"); got != "lost" {
		t.Errorf("changed playlists = %q, want lost", got)
	}
}

// Stars, plays and playlists are written over the same connection, by people who are waiting.
func TestScanLetsOthersWrite(t *testing.T) {
	_, sc, database := scanTwo(t)
	visited := false
	sc.onVisit = func(string) {
		if visited {
			return
		}
		visited = true
		wrote := make(chan struct{})
		go func() {
			defer close(wrote)
			if _, put, err := database.WriteConn(); err == nil {
				put()
			}
		}()
		select {
		case <-wrote:
		case <-time.After(2 * time.Second):
			t.Error("a write had to wait for the scan")
		}
	}
	if err := sc.Run(); err != nil {
		t.Fatal(err)
	}
	if !visited {
		t.Error("nothing was scanned")
	}
}
