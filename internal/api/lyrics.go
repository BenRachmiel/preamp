package api

import (
	"net/http"
	"os"

	"github.com/BenRachmiel/preamp/internal/scanner"
)

func (s *Server) handleGetLyricsBySongId(r *http.Request) (*SubsonicResponse, error) {
	id, err := requireParam(r, "id")
	if err != nil {
		return nil, err
	}

	filePath, _, err := s.songFile(id)
	if err != nil {
		return nil, err
	}
	if filePath == "" {
		return nil, &apiError{70, "song not found"}
	}

	f, err := os.Open(filePath)
	if err != nil {
		s.log.Error("opening file for lyrics", "path", filePath, "err", err)
		// Return empty lyrics list rather than error — file may have been moved
		resp := ok()
		resp.LyricsList = &LyricsList{}
		return resp, nil
	}
	defer f.Close()

	lyricFrames, err := scanner.ReadID3v2Lyrics(f)
	if err != nil {
		s.log.Error("reading lyrics", "path", filePath, "err", err)
		resp := ok()
		resp.LyricsList = &LyricsList{}
		return resp, nil
	}

	resp := ok()
	resp.LyricsList = toLyricsList(lyricFrames)
	return resp, nil
}

func toLyricsList(frames []scanner.LyricFrame) *LyricsList {
	if len(frames) == 0 {
		return &LyricsList{}
	}

	structured := make([]StructuredLyrics, 0, len(frames))
	for _, f := range frames {
		lines := make([]LyricLine, 0, len(f.Lines))
		for _, l := range f.Lines {
			line := LyricLine{Value: l.Value}
			if f.Synced {
				ms := l.Start
				line.Start = &ms
			}
			lines = append(lines, line)
		}
		structured = append(structured, StructuredLyrics{
			Lang:   f.Lang,
			Synced: f.Synced,
			Lines:  lines,
		})
	}
	return &LyricsList{StructuredLyrics: structured}
}
