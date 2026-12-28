package api

import (
	"net/http"

	"github.com/BenRachmiel/preamp/internal/scanner"
)

// SetScanner wires up the scanner after server creation (avoids circular init).
func (s *Server) SetScanner(sc *scanner.Scanner) {
	s.scanner = sc
}

func (s *Server) handleStartScan(r *http.Request) (*SubsonicResponse, error) {
	if p := principalFrom(r); p != nil && !p.Admin {
		return nil, &apiError{50, "only an admin can scan"}
	}
	if s.scanner == nil {
		return nil, &apiError{0, "scanner not configured"}
	}

	go func() {
		if err := s.scanner.Run(); err != nil {
			s.log.Error("scan failed", "err", err)
		}
	}()

	resp := ok()
	resp.ScanStatus = &ScanStatus{Scanning: true}
	return resp, nil
}

func (s *Server) handleGetScanStatus(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	if s.scanner != nil {
		resp.ScanStatus = &ScanStatus{
			Scanning: s.scanner.Scanning(),
			Count:    s.scanner.Count(),
		}
	} else {
		resp.ScanStatus = &ScanStatus{Scanning: false}
	}
	return resp, nil
}
