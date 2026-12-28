package scanner

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"
)

// Songs are identified by path. This file keeps a song's row, and with it its
// stars, ratings, plays and playlist entries, when its file is moved.

const (
	unknownArtist = "Unknown Artist"
	// noAudio is the fingerprint of a file with nothing but tags; it matches nothing.
	noAudio = "-"
	// fingerprintWindow is how much is hashed at the start, middle and end of the audio.
	fingerprintWindow = 64 * 1024
	id3v1Size         = 128
)

// fingerprint identifies the audio of a file independently of its ID3 tags, so
// it survives a retag. Only samples are read, to keep scanning over NFS cheap.
func fingerprint(f io.ReaderAt, start, size int64, ext string) (string, error) {
	end := size
	if ext == ".mp3" && end-start >= id3v1Size {
		magic := make([]byte, 3)
		if _, err := f.ReadAt(magic, end-id3v1Size); err != nil {
			return "", err
		}
		if string(magic) == "TAG" {
			end -= id3v1Size
		}
	}
	length := end - start
	if length <= 0 {
		return noAudio, nil
	}

	h := sha256.New()
	h.Write(binary.BigEndian.AppendUint64(nil, uint64(length)))
	window := min(length, fingerprintWindow)
	for _, off := range []int64{start, start + (length-window)/2, end - window} {
		if _, err := io.Copy(h, io.NewSectionReader(f, off, window)); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// songRow is what the index knows about a song before a scan.
type songRow struct {
	id, path, albumID, artistID, suffix, title, fingerprint string
	mtime, size                                             int64
	duration, track, disc                                   int
	albumArtistID                                           string
}

// loadSongs returns every indexed song by path.
func (s *Scanner) loadSongs() (map[string]songRow, error) {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return nil, err
	}
	defer put()

	songs := make(map[string]songRow)
	err = sqlitex.ExecuteTransient(conn, `
		SELECT s.id, s.path, s.album_id, s.artist_id, s.suffix, s.title, s.fingerprint,
		       s.file_mtime, s.size, s.duration, s.track, s.disc, al.artist_id
		FROM song s JOIN album al ON al.id = s.album_id`, &sqlitex.ExecOptions{
		ResultFunc: func(st *sqlite.Stmt) error {
			songs[st.ColumnText(1)] = songRow{
				id: st.ColumnText(0), path: st.ColumnText(1), albumID: st.ColumnText(2), artistID: st.ColumnText(3),
				suffix: st.ColumnText(4), title: st.ColumnText(5), fingerprint: st.ColumnText(6),
				mtime: st.ColumnInt64(7), size: st.ColumnInt64(8),
				duration: st.ColumnInt(9), track: st.ColumnInt(10), disc: st.ColumnInt(11),
				albumArtistID: st.ColumnText(12),
			}
			return nil
		},
	})
	return songs, err
}

// readUnseen marks the audio files the walk did not see as seen, and reads the
// ones that are not indexed.
func (s *Scanner) readUnseen(known map[string]songRow, seen map[string]bool, unreadable *[]string) ([]trackInfo, error) {
	var found []trackInfo
	err := filepath.WalkDir(s.musicDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == s.musicDir {
				return err
			}
			s.log.Warn("walk error", "path", path, "err", err)
			*unreadable = append(*unreadable, path)
			return nil
		}
		if d.IsDir() && s.excluded(path) {
			return filepath.SkipDir
		}
		ext := strings.ToLower(filepath.Ext(path))
		contentType, ok := supportedExts[ext]
		if !ok || d.IsDir() || d.Type()&os.ModeSymlink != 0 || seen[path] {
			return nil
		}
		seen[path] = true
		if _, indexed := known[path]; indexed {
			return nil // the next scan picks up any change
		}
		info, err := readTrack(path, ext, contentType, s.log)
		if err != nil {
			s.log.Warn("reading track", "path", path, "err", err)
			return nil
		}
		found = append(found, info)
		return nil
	})
	return found, err
}

// forgetVanished unmarks seen songs that share their audio with a new file and
// have since left their path, so they can be matched to it.
func forgetVanished(known map[string]songRow, seen map[string]bool, added []trackInfo) error {
	arrived := make(map[string]bool, len(added))
	for _, t := range added {
		arrived[t.fingerprint] = true
	}
	for path, row := range known {
		if !seen[path] || row.fingerprint == noAudio || !arrived[row.fingerprint] {
			continue
		}
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			delete(seen, path)
		} else if err != nil {
			return fmt.Errorf("checking %s: %w", path, err)
		}
	}
	return nil
}

// matchMoves pairs songs that left their path with new files, returning the old
// row for each new path. A pair is made only when a key singles out one of each;
// keys run from most to least specific. Anything still ambiguous is left alone.
func matchMoves(gone []songRow, added []trackInfo) map[string]songRow {
	audio := func(fp, path string, parts int) string {
		if fp == "" || fp == noAudio {
			return ""
		}
		elems := strings.Split(path, string(filepath.Separator))
		return fp + "/" + strings.Join(elems[max(len(elems)-parts, 0):], "/")
	}
	// Rows indexed before fingerprints existed can only be matched as untouched files.
	stat := func(suffix, title string, mtime, size int64, duration, track, disc int) string {
		return fmt.Sprintf("%q %q %d %d %d %d %d", suffix, title, mtime, size, duration, track, disc)
	}

	type key struct {
		old func(songRow) string
		new func(trackInfo) string
	}
	var keys []key
	for _, parts := range []int{2, 1, 0} { // folder and name, name, audio alone
		keys = append(keys, key{
			func(r songRow) string { return audio(r.fingerprint, r.path, parts) },
			func(t trackInfo) string { return audio(t.fingerprint, t.path, parts) },
		})
	}
	keys = append(keys, key{
		func(r songRow) string {
			if r.fingerprint != "" {
				return ""
			}
			return stat(r.suffix, r.title, r.mtime, r.size, r.duration, r.track, r.disc)
		},
		func(t trackInfo) string {
			return stat(t.ext, t.title, t.fileMtime, t.size, t.duration, t.track, t.disc)
		},
	})

	moves := make(map[string]songRow)
	taken := make(map[string]bool) // ids already paired
	for _, k := range keys {
		olds := make(map[string][]songRow)
		for _, r := range gone {
			if v := k.old(r); v != "" && !taken[r.id] {
				olds[v] = append(olds[v], r)
			}
		}
		news := make(map[string][]string)
		for _, t := range added {
			if _, done := moves[t.path]; !done {
				news[k.new(t)] = append(news[k.new(t)], t.path)
			}
		}
		for v, rows := range olds {
			if len(rows) == 1 && len(news[v]) == 1 {
				moves[news[v][0]] = rows[0]
				taken[rows[0].id] = true
			}
		}
	}
	return moves
}

// reviveMissing gives the new files that are missing songs come back their old
// ids, leaving alone those already recognised as moves.
func (s *Scanner) reviveMissing(added []trackInfo, moves map[string]songRow) error {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return err
	}
	defer put()

	var missing []songRow
	if err := sqlitex.ExecuteTransient(conn, `SELECT id, path, fingerprint FROM missing_song`, &sqlitex.ExecOptions{
		ResultFunc: func(st *sqlite.Stmt) error {
			missing = append(missing, songRow{id: st.ColumnText(0), path: st.ColumnText(1), fingerprint: st.ColumnText(2)})
			return nil
		},
	}); err != nil {
		return err
	}
	var unmatched []trackInfo
	for _, t := range added {
		if _, moved := moves[t.path]; !moved {
			unmatched = append(unmatched, t)
		}
	}
	found := matchMoves(missing, unmatched)
	for i, t := range added {
		if row, ok := found[t.path]; ok {
			added[i].id = row.id
		}
	}
	return nil
}

func (s *Scanner) forgetRevived() error {
	conn, put, err := s.db.WriteConn()
	if err != nil {
		return err
	}
	defer put()
	// A song that is back was added when it first was; '' is from before that was kept
	return sqlitex.ExecuteScript(conn, `
		UPDATE song SET created_at = m.created_at FROM missing_song m WHERE m.id = song.id AND m.created_at != '';
		DELETE FROM missing_song WHERE id IN (SELECT id FROM song);
		DELETE FROM missing_group WHERE id IN (SELECT id FROM album UNION ALL SELECT id FROM artist);`, nil)
}

// idMap records which new album or artist ids the songs of an old one went to.
type idMap map[string]map[string]bool

func (m idMap) add(from, to string) {
	if from == to {
		return
	}
	if m[from] == nil {
		m[from] = make(map[string]bool)
	}
	m[from][to] = true
}

type remap struct{ albums, artists idMap }

func newRemap() remap { return remap{albums: idMap{}, artists: idMap{}} }

// carryAnnotations moves stars and ratings from an album or artist that has been
// emptied to the one all its songs went to, i.e. a rename or a merge. Nothing is
// carried when it was split.
func carryAnnotations(conn *sqlite.Conn, changes remap) error {
	for _, kind := range []struct {
		ids       idMap
		name      string
		emptied   string // selects the old id only if it should hand over
		keepAdded bool   // the renamed item keeps its place in "recently added"
	}{
		{changes.albums, "album", `SELECT 1 WHERE NOT EXISTS (SELECT 1 FROM song WHERE album_id = ?1)`, true},
		// The placeholder is not an artist anyone meant to star.
		{changes.artists, "artist", `SELECT 1 FROM artist WHERE id = ?1 AND name != '` + unknownArtist + `'
			AND NOT EXISTS (SELECT 1 FROM song WHERE artist_id = ?1)
			AND NOT EXISTS (SELECT 1 FROM song s JOIN album al ON al.id = s.album_id WHERE al.artist_id = ?1)`, false},
	} {
		for from, tos := range kind.ids {
			if len(tos) != 1 {
				continue
			}
			var emptied bool
			if err := sqlitex.ExecuteTransient(conn, kind.emptied, &sqlitex.ExecOptions{
				Args:       []any{from},
				ResultFunc: func(*sqlite.Stmt) error { emptied = true; return nil },
			}); err != nil {
				return err
			}
			if !emptied {
				continue
			}
			to := slices.Collect(maps.Keys(tos))[0]
			// OR IGNORE: an annotation the destination already has wins.
			queries := []string{
				`UPDATE OR IGNORE star SET item_id = ?2 WHERE item_id = ?1 AND item_type = '` + kind.name + `'`,
				`DELETE FROM star WHERE item_id = ?1`,
				`UPDATE OR IGNORE rating SET item_id = ?2 WHERE item_id = ?1`,
				`DELETE FROM rating WHERE item_id = ?1`,
			}
			if kind.keepAdded {
				queries = append(queries, `UPDATE album SET created_at =
					MIN(created_at, (SELECT created_at FROM album WHERE id = ?1)) WHERE id = ?2`)
			}
			for _, q := range queries {
				args := []any{from}
				if strings.Contains(q, "?2") {
					args = append(args, to)
				}
				if err := sqlitex.ExecuteTransient(conn, q, &sqlitex.ExecOptions{Args: args}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
