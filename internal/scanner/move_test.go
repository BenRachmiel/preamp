package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

// audio returns a payload unique to seed, standing in for the encoded frames of one song.
func audio(seed string) string { return strings.Repeat(seed+"|", 50000) }

// writeSong writes a tagged MP3. Writing it again with other tags is a retag.
func writeSong(t *testing.T, root, rel, title, artist, album, payload string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	tag := buildID3v2Tag(map[string]string{"TIT2": title, "TPE1": artist, "TALB": album})
	if err := os.WriteFile(path, append(tag, payload...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func move(t *testing.T, root, from, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, to)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, from), filepath.Join(root, to)); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, sc *Scanner) {
	t.Helper()
	if err := sc.Run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// query returns the first column of every row, joined with commas.
func query(t *testing.T, database *db.DB, sql string, args ...any) string {
	t.Helper()
	conn, put, err := database.ReadConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	var out []string
	if err := sqlitex.ExecuteTransient(conn, sql, &sqlitex.ExecOptions{Args: args,
		ResultFunc: func(st *sqlite.Stmt) error { out = append(out, st.ColumnText(0)); return nil },
	}); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return strings.Join(out, ",")
}

func execSQL(t *testing.T, database *db.DB, sql string, args ...any) {
	t.Helper()
	conn, put, err := database.WriteConn()
	if err != nil {
		t.Fatal(err)
	}
	defer put()
	if err := sqlitex.ExecuteTransient(conn, sql, &sqlitex.ExecOptions{Args: args}); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func songID(t *testing.T, database *db.DB, root, rel string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return query(t, database, "SELECT id FROM song WHERE path = ?", filepath.Join(resolved, rel))
}

// annotate stars, rates, plays and playlists a song, and stars and rates its album and artist.
func annotate(t *testing.T, database *db.DB, id string) {
	t.Helper()
	album := query(t, database, "SELECT album_id FROM song WHERE id = ?", id)
	artist := query(t, database, "SELECT artist_id FROM song WHERE id = ?", id)
	for _, it := range [][2]string{{id, "song"}, {album, "album"}, {artist, "artist"}} {
		execSQL(t, database, "INSERT OR IGNORE INTO star (id, user_id, item_id, item_type) VALUES (?, 1, ?, ?)", db.NewID(), it[0], it[1])
		execSQL(t, database, "INSERT OR IGNORE INTO rating (user_id, item_id, rating) VALUES (1, ?, 4)", it[0])
	}
	execSQL(t, database, "INSERT INTO play_history (id, song_id, user_id) VALUES (?, ?, 1)", db.NewID(), id)
	execSQL(t, database, "INSERT OR IGNORE INTO playlist (id, user_id, name) VALUES ('p', 1, 'mix')")
	execSQL(t, database, "INSERT INTO playlist_song SELECT 'p', ?, COUNT(*) FROM playlist_song", id)
}

// checkAnnotated asserts that everything annotate added still points at the song.
func checkAnnotated(t *testing.T, database *db.DB, id string) {
	t.Helper()
	for what, sql := range map[string]string{
		"song star":     "SELECT COUNT(*) FROM star JOIN song ON song.id = item_id AND item_type = 'song' WHERE song.id = ?",
		"album star":    "SELECT COUNT(*) FROM star JOIN song ON song.album_id = item_id AND item_type = 'album' WHERE song.id = ?",
		"artist star":   "SELECT COUNT(*) FROM star JOIN song ON song.artist_id = item_id AND item_type = 'artist' WHERE song.id = ?",
		"song rating":   "SELECT COUNT(*) FROM rating JOIN song ON song.id = item_id WHERE song.id = ?",
		"album rating":  "SELECT COUNT(*) FROM rating JOIN song ON song.album_id = item_id WHERE song.id = ?",
		"artist rating": "SELECT COUNT(*) FROM rating JOIN song ON song.artist_id = item_id WHERE song.id = ?",
		"play":          "SELECT COUNT(*) FROM play_history WHERE song_id = ?",
		"playlist":      "SELECT COUNT(*) FROM playlist_song WHERE song_id = ?",
	} {
		if got := query(t, database, sql, id); got != "1" {
			t.Errorf("%s: count = %s, want 1", what, got)
		}
	}
}

// later bumps the mtime so a rewrite is noticed even on coarse filesystem clocks.
func later(t *testing.T, root, rel string) {
	t.Helper()
	at := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(root, rel), at, at); err != nil {
		t.Fatal(err)
	}
}

func TestScanRetagAndMoveKeepsIdentity(t *testing.T) {
	for _, scanBetween := range []bool{false, true} {
		root := t.TempDir()
		sc, database := setupScanner(t, root)
		writeSong(t, root, "Old/LP/01 - A.mp3", "A", "Old", "LP", audio("a"))
		writeSong(t, root, "Old/LP/02 - B.mp3", "B", "Old", "LP", audio("b"))
		run(t, sc)
		id := songID(t, database, root, "Old/LP/01 - A.mp3")
		annotate(t, database, id)

		// What rig does: retag each file (longer artist name), then move the folder.
		writeSong(t, root, "Old/LP/01 - A.mp3", "A", "Brand New", "LP", audio("a"))
		later(t, root, "Old/LP/01 - A.mp3")
		if scanBetween {
			run(t, sc) // the album is split between both artists here
		}
		writeSong(t, root, "Old/LP/02 - B.mp3", "B", "Brand New", "LP", audio("b"))
		later(t, root, "Old/LP/02 - B.mp3")
		if scanBetween {
			run(t, sc)
		}
		move(t, root, "Old/LP", "Brand New/LP")
		run(t, sc)

		if got := songID(t, database, root, "Brand New/LP/01 - A.mp3"); got != id {
			t.Fatalf("scanBetween=%v: song id = %q, want %q", scanBetween, got, id)
		}
		checkAnnotated(t, database, id)
		if got := query(t, database, "SELECT COUNT(*) FROM song"); got != "2" {
			t.Errorf("songs = %s, want 2", got)
		}
	}
}

func TestScanSplitAlbumDoesNotCarryStars(t *testing.T) {
	root := t.TempDir()
	sc, database := setupScanner(t, root)
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	writeSong(t, root, "X/LP/2.mp3", "B", "X", "LP", audio("b"))
	run(t, sc)
	album := query(t, database, "SELECT id FROM album")
	annotate(t, database, songID(t, database, root, "X/LP/1.mp3"))

	writeSong(t, root, "X/LP/1.mp3", "A", "Y", "LP", audio("a"))
	writeSong(t, root, "X/LP/2.mp3", "B", "Zed", "LP", audio("b"))
	run(t, sc)

	if got := query(t, database, "SELECT item_id FROM star WHERE item_type = 'album'"); got != album {
		t.Errorf("album star = %q, want it left on %q", got, album)
	}
}

func TestScanMoveIsNotGuessed(t *testing.T) {
	t.Run("different audio is a different song", func(t *testing.T) {
		root := t.TempDir()
		sc, database := setupScanner(t, root)
		writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
		writeSong(t, root, "keep.mp3", "K", "X", "LP", audio("k"))
		run(t, sc)
		id := songID(t, database, root, "X/LP/1.mp3")
		annotate(t, database, id)

		os.Remove(filepath.Join(root, "X/LP/1.mp3"))
		writeSong(t, root, "Y/LP/1.mp3", "A", "X", "LP", audio("z"))
		run(t, sc)

		if got := songID(t, database, root, "Y/LP/1.mp3"); got == id {
			t.Error("different audio took over the old song")
		}
		// The play is kept for the song that went missing, not handed to the new one.
		if got := query(t, database, "SELECT song_id FROM play_history"); got != id {
			t.Errorf("play is of %q, want %q", got, id)
		}
		if got := query(t, database, "SELECT COUNT(*) FROM missing_song WHERE id = ?", id); got != "1" {
			t.Errorf("missing songs = %s, want 1", got)
		}
	})

	t.Run("identical copies that cannot be told apart", func(t *testing.T) {
		root := t.TempDir()
		sc, database := setupScanner(t, root)
		writeSong(t, root, "a/LP/1.mp3", "A", "X", "LP", audio("a"))
		writeSong(t, root, "b/LP/1.mp3", "A", "Y", "LP", audio("a"))
		run(t, sc)
		ids := []string{songID(t, database, root, "a/LP/1.mp3"), songID(t, database, root, "b/LP/1.mp3")}

		move(t, root, "a/LP/1.mp3", "c/LP/1.mp3")
		move(t, root, "b/LP/1.mp3", "d/LP/1.mp3")
		run(t, sc)

		for _, rel := range []string{"c/LP/1.mp3", "d/LP/1.mp3"} {
			if got := songID(t, database, root, rel); got == ids[0] || got == ids[1] {
				t.Errorf("%s: guessed %q", rel, got)
			}
		}
	})

	t.Run("identical copies told apart by their folder", func(t *testing.T) {
		root := t.TempDir()
		sc, database := setupScanner(t, root)
		writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
		writeSong(t, root, "X/Best Of/1.mp3", "A", "X", "Best Of", audio("a"))
		run(t, sc)
		lp := songID(t, database, root, "X/LP/1.mp3")
		best := songID(t, database, root, "X/Best Of/1.mp3")

		move(t, root, "X", "Y")
		run(t, sc)

		if songID(t, database, root, "Y/LP/1.mp3") != lp || songID(t, database, root, "Y/Best Of/1.mp3") != best {
			t.Error("copies lost or swapped their identity")
		}
	})
}

// Rows indexed by an earlier release have no fingerprint yet.
func TestScanUnfingerprintedRows(t *testing.T) {
	root := t.TempDir()
	sc, database := setupScanner(t, root)
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	run(t, sc)
	id := songID(t, database, root, "X/LP/1.mp3")

	execSQL(t, database, "UPDATE song SET fingerprint = ''")
	run(t, sc)
	if got := query(t, database, "SELECT fingerprint FROM song"); got == "" {
		t.Fatal("unchanged file was not fingerprinted")
	}

	execSQL(t, database, "UPDATE song SET fingerprint = ''")
	move(t, root, "X", "Y") // moved before the upgraded server ever saw it
	run(t, sc)
	if got := songID(t, database, root, "Y/LP/1.mp3"); got != id {
		t.Errorf("song id = %q, want %q", got, id)
	}
}

func TestScanUnreadableMovedFileIsNotForgotten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read anything")
	}
	root := t.TempDir()
	sc, database := setupScanner(t, root)
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	writeSong(t, root, "keep.mp3", "K", "X", "LP", audio("k"))
	run(t, sc)
	id := songID(t, database, root, "X/LP/1.mp3")
	annotate(t, database, id)

	move(t, root, "X/LP/1.mp3", "Y/LP/1.mp3")
	if err := os.Chmod(filepath.Join(root, "Y/LP/1.mp3"), 0); err != nil {
		t.Fatal(err)
	}
	run(t, sc)
	if err := os.Chmod(filepath.Join(root, "Y/LP/1.mp3"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, sc)

	if got := songID(t, database, root, "Y/LP/1.mp3"); got != id {
		t.Fatalf("song id = %q, want %q", got, id)
	}
	checkAnnotated(t, database, id)
}

func TestScanFileMovedDuringWalk(t *testing.T) {
	for name, m := range map[string][2]string{
		"into a folder already walked": {"z/1.mp3", "a/1.mp3"}, // seen at neither path
		"into a folder not yet walked": {"a/1.mp3", "z/1.mp3"}, // seen at both
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			sc, database := setupScanner(t, root)
			writeSong(t, root, m[0], "A", "X", "LP", audio("a"))
			writeSong(t, root, "a/0.mp3", "0", "X", "LP", audio("0"))
			writeSong(t, root, "m/0.mp3", "M", "X", "LP", audio("m"))
			writeSong(t, root, "z/0.mp3", "Z", "X", "LP", audio("y"))
			run(t, sc)
			id := songID(t, database, root, m[0])
			annotate(t, database, id)

			sc.onVisit = func(path string) {
				if strings.HasSuffix(path, "m/0.mp3") {
					sc.onVisit = nil
					move(t, root, m[0], m[1])
				}
			}
			run(t, sc)

			if got := songID(t, database, root, m[1]); got != id {
				t.Fatalf("song id = %q, want %q", got, id)
			}
			checkAnnotated(t, database, id)
		})
	}
}

func TestScanRequestedWhileRunningScansAgain(t *testing.T) {
	root := t.TempDir()
	sc, database := setupScanner(t, root)
	writeSong(t, root, "a/1.mp3", "A", "X", "LP", audio("a"))
	writeSong(t, root, "m/1.mp3", "M", "X", "LP", audio("m"))

	sc.onVisit = func(path string) {
		if strings.HasSuffix(path, "m/1.mp3") {
			sc.onVisit = nil
			writeSong(t, root, "a/2.mp3", "B", "X", "LP", audio("b")) // behind the walker
			run(t, sc)
			if !sc.Scanning() {
				t.Error("Scanning() = false with a scan queued")
			}
		}
	}
	run(t, sc)

	if got := query(t, database, "SELECT COUNT(*) FROM song"); got != "3" {
		t.Errorf("songs = %s, want 3", got)
	}
	if sc.Scanning() || sc.Count() != 3 {
		t.Errorf("scanning = %v, count = %d", sc.Scanning(), sc.Count())
	}
}

func TestScanSongThatComesBackKeepsItsHistory(t *testing.T) {
	root := t.TempDir()
	sc, database := setupScanner(t, root)
	writeSong(t, root, "X/LP/1.mp3", "A", "X", "LP", audio("a"))
	writeSong(t, root, "X/LP/2.mp3", "B", "X", "LP", audio("b"))
	run(t, sc)
	id := songID(t, database, root, "X/LP/1.mp3")
	annotate(t, database, id)
	execSQL(t, database, "UPDATE song SET created_at = '2020-01-02T03:04:05' WHERE id = ?", id)

	os.Remove(filepath.Join(root, "X/LP/1.mp3"))
	run(t, sc)
	run(t, sc)
	writeSong(t, root, "X/LP/back.mp3", "A", "X", "LP", audio("a"))
	run(t, sc)

	if got := songID(t, database, root, "X/LP/back.mp3"); got != id {
		t.Fatalf("song id = %q, want %q", got, id)
	}
	checkAnnotated(t, database, id)
	if got := query(t, database, "SELECT created_at FROM song WHERE id = ?", id); got != "2020-01-02T03:04:05" {
		t.Errorf("created_at = %q, want the date it was first added", got)
	}
	if got := query(t, database, "SELECT COUNT(*) FROM missing_song"); got != "0" {
		t.Errorf("missing songs = %s, want 0", got)
	}
}
