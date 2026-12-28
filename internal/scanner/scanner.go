package scanner

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/dhowden/tag"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/db"
)

var supportedExts = map[string]string{
	".mp3":  "audio/mpeg",
	".flac": "audio/flac",
	".ogg":  "audio/ogg",
	".m4a":  "audio/mp4",
	".opus": "audio/opus",
	".wma":  "audio/x-ms-wma",
	".wav":  "audio/wav",
	".aac":  "audio/aac",
}

type Scanner struct {
	db       *db.DB
	musicDir string
	log      *slog.Logger
	scanning atomic.Bool
	count    atomic.Int64

	// Exclude lists folders, relative to the music folder, that are not indexed.
	Exclude []string

	mu     sync.Mutex // guards the start and end of a scan, and rescan
	rescan bool       // a scan was requested while one was running

	onVisit func(path string) // test hook: called for each file the walk finds
}

func New(database *db.DB, musicDir string, log *slog.Logger) *Scanner {
	// Resolve to real path for canonical base (symlink-safe).
	if resolved, err := filepath.EvalSymlinks(musicDir); err == nil {
		musicDir = resolved
	}
	return &Scanner{
		db:       database,
		musicDir: musicDir,
		log:      log,
	}
}

func (s *Scanner) Scanning() bool {
	return s.scanning.Load()
}

func (s *Scanner) Count() int {
	return int(s.count.Load())
}

// scanWorkers is the number of concurrent file-reading goroutines.
// Sized for I/O latency hiding, not CPU: workers spend most of their time
// blocked on storage syscalls, so we need enough concurrency to keep the
// storage backend saturated. Decoupled from GOMAXPROCS — CPU per worker is
// near-zero after bulk-read optimization; the limit is I/O concurrency.
const scanWorkers = 32

// trackJob carries a discovered audio file from the walker to a parse worker.
type trackJob struct {
	path        string
	ext         string
	contentType string
}

// Run scans the music directory. If a scan is already running, Run asks it to
// scan again when it is done and returns nil at once: the running walk may be
// past whatever just changed.
func (s *Scanner) Run() error {
	s.mu.Lock()
	if s.scanning.Load() {
		s.rescan = true
		s.mu.Unlock()
		return nil
	}
	s.scanning.Store(true)
	s.mu.Unlock()

	var errs []error
	for {
		errs = append(errs, s.scan())

		s.mu.Lock()
		again := s.rescan
		s.rescan = false
		s.scanning.Store(again)
		s.mu.Unlock()
		if !again {
			return errors.Join(errs...)
		}
	}
}

// scan performs one full pass over the music directory using a pipeline:
//
//	walker → parse workers (concurrent I/O) → DB writer (serialized batches)
//
// This hides NFS latency behind parallel file reads while keeping SQLite
// writes serialized on the single write connection. That is held for one batch at
// a time: stars, plays and playlists wait for it.
func (s *Scanner) scan() error {
	s.count.Store(0)

	s.log.Info("starting scan", "dir", s.musicDir, "workers", scanWorkers)

	// Existing DB state, for the incremental skip and for recognising moved files.
	knownFiles, err := s.loadSongs()
	if err != nil {
		return fmt.Errorf("loading known files: %w", err)
	}
	changes := newRemap()

	// Track which paths we see during walk for deletion detection.
	seenPaths := make(map[string]bool, len(knownFiles))

	// Collect folder art discovered during walk: dir → art file path.
	folderArt := make(map[string]string)

	// Likewise for pictures of artists.
	artistArt := make(map[string]string)

	// Tracks read in this scan, whose embedded art may have changed.
	reread := make(map[string]bool)

	// Stage 1: walker sends jobs to parse workers.
	jobs := make(chan trackJob, 100)

	// Stage 2: parse workers send results to DB writer.
	// Buffer sized to prevent DB writer backpressure from stalling I/O workers.
	results := make(chan trackInfo, 500)

	// Basenames of new files that could not be read; one may be a moved song.
	var failedMu sync.Mutex
	failed := make(map[string]bool)

	// --- Parse workers ---
	var parseWg sync.WaitGroup
	parseWg.Add(scanWorkers)
	for range scanWorkers {
		go func() {
			defer parseWg.Done()
			for job := range jobs {
				info, err := readTrack(job.path, job.ext, job.contentType, s.log)
				if err != nil {
					s.log.Warn("reading track", "path", job.path, "err", err)
					if _, ok := knownFiles[job.path]; !ok {
						failedMu.Lock()
						failed[filepath.Base(job.path)] = true
						failedMu.Unlock()
					}
					continue
				}
				results <- info
			}
		}()
	}

	// Close results channel once all workers finish.
	go func() {
		parseWg.Wait()
		close(results)
	}()

	// --- DB writer (single goroutine) ---
	const batchSize = 1000
	var writerErr error
	// New paths wait until the walk is over, when it is known whether they are
	// moved songs. A first scan has nothing to move and streams them instead.
	var added []trackInfo
	var writerWg sync.WaitGroup
	writerWg.Add(1)
	go func() {
		defer writerWg.Done()
		batch := make([]trackInfo, 0, batchSize)
		for info := range results {
			s.count.Add(1)
			reread[info.path] = true
			if _, ok := knownFiles[info.path]; !ok && len(knownFiles) > 0 {
				added = append(added, info)
				continue
			}
			batch = append(batch, info)
			if len(batch) >= batchSize {
				if err := s.insertBatch(batch, knownFiles, changes); err != nil {
					writerErr = fmt.Errorf("inserting batch: %w", err)
					// Drain remaining results so workers don't block.
					for range results {
					}
					return
				}
				batch = batch[:0]
			}
		}
		// Flush remaining.
		if len(batch) > 0 {
			if err := s.insertBatch(batch, knownFiles, changes); err != nil {
				writerErr = fmt.Errorf("inserting batch: %w", err)
			}
		}
	}()

	// Paths the walk could not read. Their contents are unknown, not deleted.
	var unreadable []string

	// --- Walker (runs in current goroutine) ---
	walkErr := filepath.WalkDir(s.musicDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == s.musicDir {
				return err
			}
			s.log.Warn("walk error", "path", path, "err", err)
			unreadable = append(unreadable, path)
			return nil
		}
		if d.IsDir() && s.excluded(path) {
			return filepath.SkipDir
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if s.onVisit != nil {
			s.onVisit(path)
		}

		ext := strings.ToLower(filepath.Ext(path))
		if contentType, ok := supportedExts[ext]; ok {
			// Skip unchanged files: cheap stat comparison avoids expensive open+read.
			seenPaths[path] = true
			info, err := d.Info()
			if err != nil {
				s.log.Warn("stat error", "path", path, "err", err)
				return nil
			}
			mtime := info.ModTime().UnixNano()
			size := info.Size()
			if known, ok := knownFiles[path]; ok && known.mtime == mtime && known.size == size && known.fingerprint != "" {
				s.count.Add(1)
				return nil
			}

			jobs <- trackJob{path: path, ext: ext, contentType: contentType}
			return nil
		}

		// Keep the first art of each kind found in a directory.
		name := strings.ToLower(d.Name())
		dir := filepath.Dir(path)
		if slices.Contains(folderArtNames, name) && folderArt[dir] == "" {
			folderArt[dir] = path
		}
		if slices.Contains(artistArtNames, name) && artistArt[dir] == "" {
			artistArt[dir] = path
		}

		return nil
	})
	close(jobs) // Signal workers that walking is done.
	writerWg.Wait()

	if walkErr != nil {
		return fmt.Errorf("walking music dir: %w", walkErr)
	}
	if writerErr != nil {
		return writerErr
	}

	// An unmounted volume looks like an empty directory. Sweeping would delete every
	// song, and stars, playlists and play history with them.
	if len(seenPaths) == 0 && len(knownFiles) > 0 {
		return fmt.Errorf("no audio files in %s but %d are indexed; leaving the index alone", s.musicDir, len(knownFiles))
	}

	// Mark-and-sweep: songs whose files are no longer on disk have moved or
	// been deleted.
	missing := func() (rows []songRow) {
		for path, row := range knownFiles {
			if !seenPaths[path] && !underAny(path, unreadable) {
				rows = append(rows, row)
			}
		}
		return rows
	}
	if len(missing()) > 0 {
		// A file moved from ahead of the walk to behind it was seen at neither
		// path. Look once more before giving up on anything.
		late, err := s.readUnseen(knownFiles, seenPaths, &unreadable)
		if err != nil {
			return fmt.Errorf("looking for moved files: %w", err)
		}
		s.count.Add(int64(len(late)))
		added = append(added, late...)
	}
	// A file moved the other way was seen at both.
	if err := forgetVanished(knownFiles, seenPaths, added); err != nil {
		return err
	}
	gone := missing()
	moves := matchMoves(gone, added)
	for path, row := range moves {
		knownFiles[path] = row
	}
	if err := s.reviveMissing(added, moves); err != nil {
		return fmt.Errorf("looking for songs that came back: %w", err)
	}
	for chunk := range slices.Chunk(added, batchSize) {
		if err := s.insertBatch(chunk, knownFiles, changes); err != nil {
			return fmt.Errorf("inserting new tracks: %w", err)
		}
	}
	if err := s.forgetRevived(); err != nil {
		return fmt.Errorf("forgetting songs that came back: %w", err)
	}
	if len(moves) > 0 {
		s.log.Info("kept moved tracks", "count", len(moves))
	}

	moved := make(map[string]bool, len(moves))
	for _, row := range moves {
		moved[row.id] = true
	}
	var deleted []string
	for _, row := range gone {
		// An unreadable new file of the same name may be this song: wait.
		if !moved[row.id] && !failed[filepath.Base(row.path)] {
			deleted = append(deleted, row.path)
		}
	}
	if len(deleted) > 0 {
		if err := s.deleteSongs(deleted); err != nil {
			return fmt.Errorf("deleting removed songs: %w", err)
		}
		s.log.Info("removed deleted tracks", "count", len(deleted))
	}

	// Assign art to albums and clear stale cover_art paths.
	if err := s.resolveAlbumArt(folderArt, reread); err != nil {
		s.log.Warn("album art resolution", "err", err)
	}

	// What is left only reads and writes the database.
	conn, put, err := s.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()

	// Update album aggregates.
	if err := s.updateAlbumStats(conn); err != nil {
		return fmt.Errorf("updating album stats: %w", err)
	}

	// Clean up orphaned albums and artists after stats update, first handing
	// their stars and ratings to whatever they were renamed to.
	if err := s.deleteOrphans(conn, changes); err != nil {
		return fmt.Errorf("deleting orphans: %w", err)
	}

	// Artists may use the cover of an album, so this comes after orphans are gone.
	if err := s.resolveArtistArt(conn, artistArt); err != nil {
		s.log.Warn("artist art resolution", "err", err)
	}

	if err := db.RebuildSearch(conn); err != nil {
		return fmt.Errorf("rebuilding search tables: %w", err)
	}

	// Give the query planner fresh statistics after bulk changes.
	if err := sqlitex.ExecuteTransient(conn, "PRAGMA optimize", nil); err != nil {
		return fmt.Errorf("pragma optimize: %w", err)
	}

	s.log.Info("scan complete", "tracks", s.count.Load())
	return nil
}

// underAny reports whether path is one of dirs or lies inside one.
func underAny(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool {
		return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
	})
}

type trackInfo struct {
	path        string
	ext         string // without dot
	contentType string
	size        int64
	fileMtime   int64 // stat ModTime().UnixNano()
	title       string
	artist      string
	albumArtist string
	album       string
	genre       string
	year        int
	track       int
	disc        int
	rg          replayGain
	lyrics      string // empty when the format is not read for lyrics
	duration    int    // seconds
	bitrate     int    // kbps
	fingerprint string
	id          string // of the missing song this is; empty for any other
}

func readTrack(path, ext, contentType string, log *slog.Logger) (info trackInfo, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic reading tags: %v", r)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return trackInfo{}, err
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return trackInfo{}, err
	}

	info = trackInfo{
		path:        path,
		ext:         strings.TrimPrefix(ext, "."),
		contentType: contentType,
		size:        stat.Size(),
		fileMtime:   stat.ModTime().UnixNano(),
	}

	var audioOffset int64

	// Use lightweight ID3v2 reader for MP3 — seeks past APIC frames
	// without reading their data from disk at all.
	if ext == ".mp3" {
		tags, ok, err := readID3v2(f)
		if err != nil {
			return trackInfo{}, fmt.Errorf("reading ID3 tag: %w", err)
		}
		info.lyrics = tags.lyrics
		if ok {
			info.title = tags.title
			info.artist = tags.artist
			info.albumArtist = tags.albumArtist
			info.album = tags.album
			info.genre = tags.genre
			info.year = tags.year
			info.track = tags.track
			info.disc = tags.disc
			info.rg = tags.rg
			audioOffset = tags.tagSize
		}
	} else {
		// Fallback to dhowden/tag for FLAC, OGG, M4A, etc.
		meta, tagErr := tag.ReadFrom(f)
		if tagErr == nil {
			info.title = meta.Title()
			info.artist = meta.Artist()
			info.albumArtist = meta.AlbumArtist()
			info.album = meta.Album()
			info.genre = meta.Genre()
			info.year = meta.Year()
			t, _ := meta.Track()
			info.track = t
			d, _ := meta.Disc()
			info.disc = d
		}
	}

	// Fill in defaults from filename/path.
	if info.title == "" {
		info.title = strings.TrimSuffix(filepath.Base(path), ext)
	}
	if info.artist == "" {
		info.artist = unknownArtist
	}
	if info.albumArtist == "" {
		info.albumArtist = info.artist
	}
	if info.album == "" {
		info.album = filepath.Base(filepath.Dir(path))
	}

	// Parse duration from the same open file handle.
	// For MP3, audioOffset lets us skip re-reading the ID3 header.
	dur, bitrate := parseDuration(f, stat.Size(), audioOffset, ext, log)
	if dur > 0 {
		info.duration = dur
		info.bitrate = bitrate
	}

	if info.fingerprint, err = fingerprint(f, audioOffset, stat.Size(), ext); err != nil {
		return trackInfo{}, fmt.Errorf("fingerprinting: %w", err)
	}

	return info, nil
}

// insertBatch writes tracks. known maps a track's path to the row it had
// before, whose album and artist changes are recorded in changes.
func (s *Scanner) insertBatch(tracks []trackInfo, known map[string]songRow, changes remap) (err error) {
	conn, put, err := s.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()

	endFn, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer endFn(&err)

	// Cache artist/album IDs to avoid repeated lookups within batch.
	artistIDs := make(map[string]string) // artist name → id
	albumIDs := make(map[string]string)  // "album artist\x00album" → id
	artist := func(name string) (string, error) {
		if id, ok := artistIDs[name]; ok {
			return id, nil
		}
		id, err := s.upsertArtist(conn, name)
		if err != nil {
			return "", err
		}
		artistIDs[name] = id
		return id, nil
	}

	for _, t := range tracks {
		artistID, err := artist(t.artist)
		if err != nil {
			return err
		}
		albumArtistID, err := artist(t.albumArtist)
		if err != nil {
			return err
		}

		// Upsert album.
		albumKey := t.albumArtist + "\x00" + t.album
		albumID, ok := albumIDs[albumKey]
		if !ok {
			albumID, err = s.upsertAlbum(conn, albumArtistID, t.album, t.year, t.genre)
			if err != nil {
				return err
			}
			albumIDs[albumKey] = albumID
		}

		if old, ok := known[t.path]; ok {
			changes.albums.add(old.albumID, albumID)
			changes.artists.add(old.artistID, artistID)
			changes.artists.add(old.albumArtistID, albumArtistID)
			// A moved song: repoint its row so the upsert updates it.
			if old.path != t.path {
				if err = sqlitex.ExecuteTransient(conn, `UPDATE song SET path = ? WHERE id = ?`,
					&sqlitex.ExecOptions{Args: []any{t.path, old.id}}); err != nil {
					return err
				}
			}
		}

		// Upsert song (by path).
		err = s.upsertSong(conn, t, artistID, albumID)
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *Scanner) upsertArtist(conn *sqlite.Conn, name string) (string, error) {
	id := db.NewID()
	var resultID string
	err := sqlitex.ExecuteTransient(conn, `
		INSERT INTO artist (id, name) VALUES (
			COALESCE((SELECT id FROM missing_group WHERE artist_id = '' AND name = ?2), ?1), ?2)
		ON CONFLICT(name) DO UPDATE SET name = name
		RETURNING id
	`, &sqlitex.ExecOptions{
		Args: []any{id, name},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			resultID = stmt.ColumnText(0)
			return nil
		},
	})
	return resultID, err
}

func (s *Scanner) upsertAlbum(conn *sqlite.Conn, artistID, name string, year int, genre string) (string, error) {
	id := db.NewID()
	var resultID string
	err := sqlitex.ExecuteTransient(conn, `
		INSERT INTO album (id, artist_id, name, year, genre) VALUES (
			COALESCE((SELECT id FROM missing_group WHERE artist_id = ?2 AND name = ?3), ?1), ?2, ?3, ?4, ?5)
		ON CONFLICT(artist_id, name) DO UPDATE SET year = excluded.year, genre = excluded.genre
		RETURNING id
	`, &sqlitex.ExecOptions{
		Args: []any{id, artistID, name, year, genre},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			resultID = stmt.ColumnText(0)
			return nil
		},
	})
	return resultID, err
}

func (s *Scanner) upsertSong(conn *sqlite.Conn, t trackInfo, artistID, albumID string) error {
	id := t.id
	if id == "" {
		id = db.NewID()
	}
	return sqlitex.ExecuteTransient(conn, `
		INSERT INTO song (id, album_id, artist_id, title, track, disc, year, genre,
		                   duration, size, suffix, bitrate, content_type, path, file_mtime,
		                   rg_track_gain, rg_track_peak, rg_album_gain, rg_album_peak, fingerprint, lyrics)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))
		ON CONFLICT(path) DO UPDATE SET
			title=excluded.title, track=excluded.track, disc=excluded.disc,
			year=excluded.year, genre=excluded.genre, duration=excluded.duration,
			size=excluded.size, suffix=excluded.suffix, bitrate=excluded.bitrate,
			content_type=excluded.content_type, artist_id=excluded.artist_id,
			album_id=excluded.album_id, file_mtime=excluded.file_mtime,
			rg_track_gain=excluded.rg_track_gain, rg_track_peak=excluded.rg_track_peak,
			rg_album_gain=excluded.rg_album_gain, rg_album_peak=excluded.rg_album_peak,
			fingerprint=excluded.fingerprint, lyrics=excluded.lyrics
	`, &sqlitex.ExecOptions{
		Args: []any{
			id, albumID, artistID, t.title, t.track, t.disc, t.year, t.genre,
			t.duration, t.size, t.ext, t.bitrate, t.contentType, t.path, t.fileMtime,
			nullable(t.rg.trackGain), nullable(t.rg.trackPeak),
			nullable(t.rg.albumGain), nullable(t.rg.albumPeak), t.fingerprint, t.lyrics,
		},
	})
}

// nullable binds a missing value as SQL NULL.
func nullable(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func (s *Scanner) updateAlbumStats(conn *sqlite.Conn) error {
	return sqlitex.ExecuteTransient(conn, `
		UPDATE album SET song_count = agg.cnt, duration = agg.dur
		FROM (
			SELECT album_id, COUNT(*) AS cnt, COALESCE(SUM(duration), 0) AS dur
			FROM song GROUP BY album_id
		) agg
		WHERE album.id = agg.album_id
	`, nil)
}

// deleteSongs removes songs for paths that no longer exist on disk. Plays, stars
// and playlist entries stay, and such a song is remembered in missing_song so
// that they apply again if its audio returns. Batches in chunks of 500.
func (s *Scanner) deleteSongs(paths []string) error {
	conn, put, err := s.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()

	const chunkSize = 500
	for i := 0; i < len(paths); i += chunkSize {
		end := i + chunkSize
		if end > len(paths) {
			end = len(paths)
		}
		chunk := paths[i:end]

		endFn, err := sqlitex.ImmediateTransaction(conn)
		if err != nil {
			return err
		}

		// Build placeholder list.
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1] // trim trailing comma
		args := make([]any, len(chunk))
		for j, p := range chunk {
			args[j] = p
		}

		// Collect song IDs for the paths being deleted.
		var songIDs []string
		err = sqlitex.ExecuteTransient(conn,
			`SELECT id FROM song WHERE path IN (`+placeholders+`)`,
			&sqlitex.ExecOptions{
				Args: args,
				ResultFunc: func(stmt *sqlite.Stmt) error {
					songIDs = append(songIDs, stmt.ColumnText(0))
					return nil
				},
			})
		if err != nil {
			endFn(&err)
			return err
		}

		if len(songIDs) > 0 {
			idPlaceholders := strings.Repeat("?,", len(songIDs))
			idPlaceholders = idPlaceholders[:len(idPlaceholders)-1]
			idArgs := make([]any, len(songIDs))
			for j, id := range songIDs {
				idArgs[j] = id
			}

			for _, q := range []string{
				`INSERT OR REPLACE INTO missing_song (id, fingerprint, path, title, artist, album, created_at)
				 SELECT s.id, s.fingerprint, s.path, s.title, a.name, al.name, s.created_at
				 FROM song s JOIN artist a ON a.id = s.artist_id JOIN album al ON al.id = s.album_id
				 WHERE s.id IN (` + idPlaceholders + `) AND (
				       EXISTS (SELECT 1 FROM play_history WHERE song_id = s.id)
				    OR EXISTS (SELECT 1 FROM star WHERE item_id = s.id)
				    OR EXISTS (SELECT 1 FROM rating WHERE item_id = s.id)
				    OR EXISTS (SELECT 1 FROM playlist_song WHERE song_id = s.id))`,
				`UPDATE playlist SET updated_at = strftime('%Y-%m-%dT%H:%M:%S', 'now')
				 WHERE id IN (SELECT playlist_id FROM playlist_song WHERE song_id IN (` + idPlaceholders + `))`,
			} {
				if err = sqlitex.ExecuteTransient(conn, q, &sqlitex.ExecOptions{Args: idArgs}); err != nil {
					endFn(&err)
					return err
				}
			}
		}

		// Delete the songs themselves by path.
		err = sqlitex.ExecuteTransient(conn,
			`DELETE FROM song WHERE path IN (`+placeholders+`)`,
			&sqlitex.ExecOptions{Args: args})
		if err != nil {
			endFn(&err)
			return err
		}

		endFn(&err)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Scanner) excluded(path string) bool {
	rel, err := filepath.Rel(s.musicDir, path)
	return err == nil && slices.Contains(s.Exclude, rel)
}

// deleteOrphans removes albums with no songs, and artists with neither songs nor albums.
func (s *Scanner) deleteOrphans(conn *sqlite.Conn, changes remap) (err error) {
	endFn, err := sqlitex.ImmediateTransaction(conn)
	if err != nil {
		return err
	}
	defer endFn(&err)

	if err := carryAnnotations(conn, changes); err != nil {
		return fmt.Errorf("carrying stars and ratings: %w", err)
	}
	// Remember the ids of those that are starred or rated, for when they return.
	const annotated = `(EXISTS (SELECT 1 FROM star WHERE item_id = x.id) OR EXISTS (SELECT 1 FROM rating WHERE item_id = x.id))`
	for _, query := range []string{
		`INSERT OR REPLACE INTO missing_group (id, artist_id, name) SELECT id, artist_id, name FROM album x
		 WHERE id NOT IN (SELECT album_id FROM song) AND ` + annotated,
		`INSERT OR REPLACE INTO missing_group (id, artist_id, name) SELECT id, '', name FROM artist x
		 WHERE id NOT IN (SELECT artist_id FROM song)
		   AND id NOT IN (SELECT artist_id FROM album WHERE id IN (SELECT album_id FROM song))
		   -- A remembered album is found again by its artist's id.
		   AND (id IN (SELECT artist_id FROM missing_group) OR ` + annotated + `)`,
	} {
		if err := sqlitex.ExecuteTransient(conn, query, nil); err != nil {
			return err
		}
	}
	if err := sqlitex.ExecuteTransient(conn,
		`DELETE FROM album WHERE id NOT IN (SELECT DISTINCT album_id FROM song)`, nil); err != nil {
		return err
	}
	return sqlitex.ExecuteTransient(conn,
		`DELETE FROM artist WHERE id NOT IN (SELECT artist_id FROM album)
			AND id NOT IN (SELECT artist_id FROM song)`, nil)
}
