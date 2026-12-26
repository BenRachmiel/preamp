package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BenRachmiel/preamp/internal/db"
)

// A database failure is an internal error, not a missing item, and its cause stays in the log.
func TestDatabaseFailure(t *testing.T) {
	srv := testServer(t)
	closed, err := db.Open(t.TempDir() + "/closed.db")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	srv.db = closed

	for _, path := range []string{"getAlbum?id=alb1", "getArtist?id=art1", "getSong?id=s1", "getPlaylist?id=p", "star?id=s1", "stream?id=s1"} {
		resp := getJSON(t, srv, "/rest/"+path+"&u=alice")
		e, _ := resp["error"].(map[string]any)
		if resp["status"] != "failed" || e["code"] != float64(0) || e["message"] != "internal error" {
			t.Errorf("%s: got %v", path, resp)
		}
	}

	w := httptest.NewRecorder()
	srv.AdminHandler().ServeHTTP(w, httptest.NewRequest("GET", "/admin/stats", nil))
	if w.Code != http.StatusInternalServerError || strings.TrimSpace(w.Body.String()) != `{"error":"internal error"}` {
		t.Errorf("admin: got %d %s", w.Code, w.Body)
	}
}
