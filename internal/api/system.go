package api

import "net/http"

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
	resp := ok()
	resp.User = &User{
		Username:          username,
		ScrobblingEnabled: true,
		AdminRole:         true,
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
