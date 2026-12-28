package api

import (
	"log/slog"
	"net/http"
	"net/http/pprof"
	"net/url"
	"sync"
	"time"

	"github.com/BenRachmiel/preamp/internal/config"
	"github.com/BenRachmiel/preamp/internal/db"
	"github.com/BenRachmiel/preamp/internal/scanner"
)

type Server struct {
	cfg           *config.Config
	db            *db.DB
	log           *slog.Logger
	mux           *http.ServeMux // top-level mux dispatching /rest/ and /manage/
	subsonicMux   *http.ServeMux // Subsonic API routes
	adminMux      *http.ServeMux // Admin API routes
	scanner       *scanner.Scanner
	manageHandler http.Handler
	authFailures  sync.Map // IP → *failureEntry
	apiKeyCache   sync.Map // sha256(apiKey) [32]byte → *apiKeyCacheEntry
	bcryptScan    sync.Mutex
}

func NewServer(cfg *config.Config, database *db.DB, log *slog.Logger) *Server {
	s := &Server{
		cfg:         cfg,
		db:          database,
		log:         log,
		mux:         http.NewServeMux(),
		subsonicMux: http.NewServeMux(),
		adminMux:    http.NewServeMux(),
	}
	s.subsonicRoutes()
	s.adminRoutes()
	s.wireTopMux()
	return s
}

// SetManageHandler sets the management UI handler for /manage/ routes.
func (s *Server) SetManageHandler(h http.Handler) {
	s.manageHandler = h
	s.wireTopMux()
}

func (s *Server) wireTopMux() {
	s.mux = s.publicMux()
}

// publicMux routes the public port: the Subsonic API and the management UI.
func (s *Server) publicMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/rest/", s.authMiddleware(s.subsonicMux))
	// OpenSubsonic requires this endpoint to answer without credentials.
	mux.Handle("/rest/getOpenSubsonicExtensions", s.subsonicMux)
	mux.Handle("/rest/getOpenSubsonicExtensions.view", s.subsonicMux)
	if s.manageHandler != nil {
		mux.Handle("/manage/", s.manageHandler)
		mux.Handle("/manage", s.manageHandler)
	}
	return mux
}

// Handler returns the combined handler (Subsonic + manage) for backward compat.
func (s *Server) Handler() http.Handler {
	return s.loggingMiddleware(s.maxBodyMiddleware(s.mux))
}

// SubsonicHandler returns the handler for the Subsonic API port (:4533).
func (s *Server) SubsonicHandler() http.Handler {
	return s.loggingMiddleware(s.maxBodyMiddleware(s.publicMux()))
}

// AdminHandler returns the handler for the admin API port (:4534).
func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /admin/playhistory", s.collectorAuth(s.admin(s.handlePlayHistory)))
	mux.Handle("/", s.adminAuthMiddleware(s.adminMux))
	// rig's Subsonic calls, made for whoever the trusted headers name.
	mux.Handle("/rest/", s.internalMiddleware(s.subsonicMux))

	return s.loggingMiddleware(s.maxBodyMiddleware(mux))
}

// DebugHandler serves pprof. It has no auth, and heap dumps hold secrets, so it
// gets a listener of its own.
func DebugHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	return mux
}

func (s *Server) maxBodyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// redactQuery hides the credentials in a query. The token and salt of token auth
// count: together they log in as well as the password does.
func redactQuery(q url.Values) string {
	redacted := make(url.Values, len(q))
	for k, v := range q {
		switch k {
		case "p", "apiKey", "t", "s":
			redacted[k] = []string{"***"}
		default:
			redacted[k] = v
		}
	}
	return redacted.Encode()
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.log.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"query", redactQuery(r.URL.Query()),
			"status", rec.status,
			"duration", time.Since(start),
		)
	})
}

func (s *Server) subsonicRoutes() {
	route := func(pattern string, handler http.HandlerFunc) {
		s.subsonicMux.HandleFunc("GET /rest/"+pattern, handler)
		s.subsonicMux.HandleFunc("POST /rest/"+pattern, handler)
		s.subsonicMux.HandleFunc("GET /rest/"+pattern+".view", handler)
		s.subsonicMux.HandleFunc("POST /rest/"+pattern+".view", handler)
	}
	sub := func(pattern string, handler func(*http.Request) (*SubsonicResponse, error)) {
		route(pattern, s.subsonic(handler))
	}

	// System
	sub("ping", s.handlePing)
	sub("getLicense", s.handleGetLicense)
	sub("getOpenSubsonicExtensions", s.handleGetOpenSubsonicExtensions)
	sub("getUser", s.handleGetUser)

	// Browsing
	sub("getMusicFolders", s.handleGetMusicFolders)
	sub("getArtists", s.handleGetArtists)
	sub("getArtist", s.handleGetArtist)
	sub("getAlbum", s.handleGetAlbum)
	sub("getSong", s.handleGetSong)
	sub("getGenres", s.handleGetGenres)

	// Search
	sub("search3", s.handleSearch3)

	// Media
	route("stream", s.media(s.handleStream))
	route("download", s.media(s.handleDownload))
	route("getCoverArt", s.media(s.handleGetCoverArt))

	// Lists
	sub("getAlbumList2", s.handleGetAlbumList2)
	sub("getRandomSongs", s.handleGetRandomSongs)
	sub("getStarred2", s.handleGetStarred2)
	sub("getSongsByGenre", s.handleGetSongsByGenre)

	// Lyrics (OpenSubsonic)
	sub("getLyricsBySongId", s.handleGetLyricsBySongId)

	// Annotation
	sub("star", s.handleStar)
	sub("unstar", s.handleUnstar)
	sub("scrobble", s.handleScrobble)
	sub("setRating", s.handleSetRating)

	// Playlists
	sub("getPlaylists", s.handleGetPlaylists)
	sub("getPlaylist", s.handleGetPlaylist)
	sub("createPlaylist", s.handleCreatePlaylist)
	sub("updatePlaylist", s.handleUpdatePlaylist)
	sub("deletePlaylist", s.handleDeletePlaylist)

	// Info
	sub("getArtistInfo", s.handleGetArtistInfo2)
	sub("getArtistInfo2", s.handleGetArtistInfo2)
	sub("getAlbumInfo", s.handleGetAlbumInfo2)
	sub("getAlbumInfo2", s.handleGetAlbumInfo2)
	sub("getSimilarSongs", s.handleGetSimilarSongs2)
	sub("getSimilarSongs2", s.handleGetSimilarSongs2)
	sub("getTopSongs", s.handleGetTopSongs)

	// Scanning
	sub("startScan", s.handleStartScan)
	sub("getScanStatus", s.handleGetScanStatus)
}

func (s *Server) adminRoutes() {
	// Anyone signed in may ask who they are, whatever their status.
	s.adminMux.HandleFunc("GET /admin/whoami", s.admin(s.handleAdminWhoami))

	user := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		s.adminMux.HandleFunc(pattern, s.admin(s.activeOnly(h)))
	}
	user("GET /admin/credentials", s.handleAdminListCredentials)
	user("POST /admin/credentials", s.handleAdminCreateCredential)
	user("POST /admin/credentials/{id}/renew", s.handleAdminRenewCredential)
	user("DELETE /admin/credentials/{id}", s.handleAdminDeleteCredential)
	user("GET /admin/stats", s.handleAdminStats)
	user("GET /admin/listening", s.handleListening)
	user("GET /admin/history", s.handleHistory)
	user("GET /admin/playcounts", s.handlePlayCounts)
	user("GET /admin/issues", s.handleAdminIssues)
	user("GET /admin/scan", s.handleAdminGetScanStatus)

	admin := func(pattern string, h func(http.ResponseWriter, *http.Request) error) {
		s.adminMux.HandleFunc(pattern, s.admin(s.adminOnly(h)))
	}
	admin("POST /admin/scan", s.handleAdminStartScan)
	admin("GET /admin/users", s.handleAdminListUsers)
	admin("PATCH /admin/users/{id}", s.handleAdminUpdateUser)
	admin("DELETE /admin/users/{id}", s.handleAdminDeleteUser)
}
