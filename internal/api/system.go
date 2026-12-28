package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/BenRachmiel/preamp/internal/db"
)

func (s *Server) handlePing(r *http.Request) (*SubsonicResponse, error) {
	return ok(), nil
}

func (s *Server) handleGetLicense(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	resp.License = &License{Valid: true}
	return resp, nil
}

func (s *Server) handleGetOpenSubsonicExtensions(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	resp.OpenSubsonicExt = []OpenSubsonicExt{
		{Name: "apiKeyAuthentication", Versions: []int{1}},
		{Name: "songLyrics", Versions: []int{1}},
	}
	return resp, nil
}

func (s *Server) handleGetUser(r *http.Request) (*SubsonicResponse, error) {
	username := r.FormValue("username")
	if username == "" {
		return nil, &apiError{10, "missing required param: username"}
	}
	// Without authentication there may be no caller to compare with.
	admin := true
	if p := principalFrom(r); p != nil {
		// Clients set up before users existed may still go by the subject.
		self := strings.EqualFold(username, p.Name) || username == p.Subject
		if !self && !p.Admin {
			return nil, &apiError{50, "only an admin can see other users"}
		}
		admin = p.Admin
		if !self {
			u, err := s.db.UserBy("WHERE name = ?", username)
			if errors.Is(err, db.ErrNoUser) {
				return nil, &apiError{70, "user not found"}
			} else if err != nil {
				return nil, err
			}
			admin = s.access().Admin(u)
		}
	}
	resp := ok()
	resp.User = &User{
		Username:          username,
		ScrobblingEnabled: true,
		AdminRole:         admin,
		SettingsRole:      true,
		DownloadRole:      true,
		UploadRole:        false,
		PlaylistRole:      true,
		CoverArtRole:      true,
		CommentRole:       false,
		PodcastRole:       false,
		StreamRole:        true,
		JukeboxRole:       false,
		ShareRole:         true,
		Folder:            []int{1},
	}
	return resp, nil
}

func (s *Server) handleGetMusicFolders(r *http.Request) (*SubsonicResponse, error) {
	resp := ok()
	resp.MusicFolders = &MusicFolders{
		Folders: []MusicFolder{
			{ID: 1, Name: "Music"},
		},
	}
	return resp, nil
}
