package api

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/disintegration/imaging"
	"zombiezen.com/go/sqlite"
	"zombiezen.com/go/sqlite/sqlitex"

	"github.com/BenRachmiel/preamp/internal/scanner"
)

// handleStream serves audio, optionally slicing to a time range.
// Query params: startTime (seconds, float), duration (seconds, float).
// If both are present and the format supports native slicing, only that
// portion is returned. Otherwise the full file is served.

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	startStr := r.FormValue("startTime")
	durStr := r.FormValue("duration")

	if startStr != "" && durStr != "" {
		startTime, err1 := strconv.ParseFloat(startStr, 64)
		dur, err2 := strconv.ParseFloat(durStr, 64)
		if err1 == nil && err2 == nil && startTime >= 0 && dur > 0 {
			s.serveSlicedAudio(w, r, startTime, dur)
			return
		}
	}
	s.serveAudioFile(w, r)
}

// serveSlicedAudio attempts format-aware slicing; falls back to full-file serve.
func (s *Server) serveSlicedAudio(w http.ResponseWriter, r *http.Request, startTime, duration float64) {
	f, stat, contentType, ok := s.openSong(w, r)
	if !ok {
		return
	}
	defer f.Close()

	fileSize := stat.Size()
	ext := strings.ToLower(filepath.Ext(f.Name()))

	var handled bool
	switch ext {
	case ".mp3":
		handled = sliceMP3(w, f, fileSize, contentType, startTime, duration)
	case ".flac":
		handled = sliceFLAC(w, f, fileSize, contentType, startTime, duration)
	case ".wav":
		handled = sliceWAV(w, f, fileSize, contentType, startTime, duration)
	}

	if !handled {
		// Unsupported format or parse failure — serve full file.
		w.Header().Set("Content-Type", contentType)
		http.ServeContent(w, r, f.Name(), stat.ModTime(), f)
	}
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	s.serveAudioFile(w, r)
}

func (s *Server) serveAudioFile(w http.ResponseWriter, r *http.Request) {
	f, stat, contentType, ok := s.openSong(w, r)
	if !ok {
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", contentType)
	// http.ServeContent handles Range requests, Content-Length, sendfile.
	http.ServeContent(w, r, f.Name(), stat.ModTime(), f)
}

// openSong opens the audio file of the requested song. If it cannot, it writes
// the error response and returns false.
func (s *Server) openSong(w http.ResponseWriter, r *http.Request) (f *os.File, stat os.FileInfo, contentType string, ok bool) {
	id := r.FormValue("id")
	if id == "" {
		writeError(w, r, 10, "missing parameter: id")
		return nil, nil, "", false
	}
	path, contentType, err := s.songFile(id)
	if err != nil {
		writeError(w, r, 0, "database error")
		return nil, nil, "", false
	}
	if path == "" {
		writeError(w, r, 70, "song not found")
		return nil, nil, "", false
	}

	f, err = os.Open(path)
	if err != nil {
		s.log.Error("opening audio file", "path", path, "err", err)
		writeError(w, r, 0, "file not accessible")
		return nil, nil, "", false
	}
	stat, err = f.Stat()
	if err != nil {
		f.Close()
		writeError(w, r, 0, "file not accessible")
		return nil, nil, "", false
	}
	return f, stat, contentType, true
}

// songFile looks up a song's path, which is empty if there is no such song. The
// connection is released before anything is sent: a client may take minutes to
// read a file, and a few of them would use up the pool.
func (s *Server) songFile(id string) (path, contentType string, err error) {
	conn, put, err := s.db.ReadConn()
	if err != nil {
		return "", "", err
	}
	defer put()

	err = sqlitex.ExecuteTransient(conn, `SELECT path, content_type FROM song WHERE id = ?`, &sqlitex.ExecOptions{
		Args: []any{id},
		ResultFunc: func(stmt *sqlite.Stmt) error {
			path, contentType = stmt.ColumnText(0), stmt.ColumnText(1)
			return nil
		},
	})
	return path, contentType, err
}

// Cover art IDs are these prefixes followed by an album or artist ID.
const (
	coverArtPrefix  = "al-"
	artistArtPrefix = "ar-"
)

const (
	minCoverArtSize = 32
	maxCoverArtSize = 1024
)

func (s *Server) handleGetCoverArt(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if id == "" {
		writeError(w, r, 10, "missing parameter: id")
		return
	}

	coverPath, err := s.coverPath(id)
	if err != nil || coverPath == "" {
		http.NotFound(w, r)
		return
	}

	servePath := coverPath

	// Handle size parameter — lazy resize with disk cache.
	if sizeStr := r.FormValue("size"); sizeStr != "" {
		size, parseErr := strconv.Atoi(sizeStr)
		if parseErr == nil && size > 0 {
			size = max(minCoverArtSize, min(size, maxCoverArtSize))
			resized, resizeErr := s.resizedCoverArt(coverPath, size)
			if resizeErr != nil {
				s.log.Error("resizing cover art", "path", coverPath, "size", size, "err", resizeErr)
			} else {
				servePath = resized
			}
		}
	}

	f, modTime, err := openArt(servePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	name := servePath
	if scanner.IsAudio(name) {
		name = "" // the type is that of the picture, which ServeContent detects
	}

	// The URL stays the same when the art is replaced, so clients must come back.
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, name, modTime, f)
}

// openArt opens the image at a cover_art path, which may be embedded in an audio file.
func openArt(path string) (io.ReadSeekCloser, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	stat, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, time.Time{}, err
	}
	if !scanner.IsAudio(path) {
		return f, stat.ModTime(), nil
	}
	defer f.Close()
	picture, err := scanner.EmbeddedArt(f)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("reading embedded art: %w", err)
	}
	if picture == nil {
		return nil, time.Time{}, fmt.Errorf("no embedded art in %s", path)
	}
	return pictureReader{bytes.NewReader(picture)}, stat.ModTime(), nil
}

type pictureReader struct{ *bytes.Reader }

func (pictureReader) Close() error { return nil }

// coverPath looks up the art with the given ID, which is empty if there is none.
// An ID without a prefix is that of an album.
func (s *Server) coverPath(id string) (path string, err error) {
	query, itemID := `SELECT cover_art FROM album WHERE id = ?`, strings.TrimPrefix(id, coverArtPrefix)
	if artistID, ok := strings.CutPrefix(id, artistArtPrefix); ok {
		query, itemID = `SELECT cover_art FROM artist WHERE id = ?`, artistID
	}

	conn, put, err := s.db.ReadConn()
	if err != nil {
		return "", err
	}
	defer put()

	err = sqlitex.ExecuteTransient(conn, query, &sqlitex.ExecOptions{
		Args:       []any{itemID},
		ResultFunc: func(stmt *sqlite.Stmt) error { path = stmt.ColumnText(0); return nil },
	})
	return path, err
}

// resizedCoverArt returns the path to a resized cover art image, creating it
// on demand if it doesn't exist. Cached in CoverArtDir, since the music volume may
// be read-only, under a hash of the original's path.
// Uses atomic write (temp file + rename) to avoid serving corrupt files on concurrent requests.
func (s *Server) resizedCoverArt(originalPath string, size int) (string, error) {
	dir := s.cfg.CoverArtDir
	base := fmt.Sprintf("%x", sha256.Sum256([]byte(originalPath)))
	resizedPath := filepath.Join(dir, fmt.Sprintf("%s_%d.jpg", base, size))

	// Return the cached version unless the original has been replaced since.
	original, err := os.Stat(originalPath)
	if err != nil {
		return "", fmt.Errorf("checking original: %w", err)
	}
	if cached, err := os.Stat(resizedPath); err == nil && !cached.ModTime().Before(original.ModTime()) {
		return resizedPath, nil
	}

	f, _, err := openArt(originalPath)
	if err != nil {
		return "", fmt.Errorf("opening image: %w", err)
	}
	defer f.Close()
	src, err := imaging.Decode(f)
	if err != nil {
		return "", fmt.Errorf("decoding image: %w", err)
	}

	resized := imaging.Fit(src, size, size, imaging.CatmullRom)

	// Write to temp file, then atomic rename to avoid serving partial writes.
	tmp, err := os.CreateTemp(dir, base+"_*.tmp")
	if err != nil {
		return "", fmt.Errorf("creating temp file: %w", err)
	}
	tmpPath := tmp.Name()

	if err := imaging.Encode(tmp, resized, imaging.JPEG); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", fmt.Errorf("encoding resized image: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("closing temp file: %w", err)
	}
	if err := os.Rename(tmpPath, resizedPath); err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("renaming resized image: %w", err)
	}

	return resizedPath, nil
}
