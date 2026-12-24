package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// Clients that stop reading must not hold database connections, which every
// other request needs too.
func TestStalledStreamsDoNotBlockRequests(t *testing.T) {
	srv := testServer(t)
	path, _ := seedDataWithFiles(t, srv)
	// Larger than the socket buffers, so that sending it cannot finish.
	if err := os.Truncate(path, 64<<20); err != nil {
		t.Fatalf("Truncate: %v", err)
	}
	ts := httptest.NewServer(srv.SubsonicHandler())
	defer ts.Close()
	client := &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 2 * time.Second}}

	const stalled = 8 // more than the read pool holds
	for i := range stalled {
		resp, err := client.Get(ts.URL + "/rest/stream?u=alice&id=s1")
		if err != nil {
			t.Fatalf("stream %d: %v", i, err)
		}
		defer resp.Body.Close()
	}

	resp, err := client.Get(ts.URL + "/rest/getArtists?u=alice")
	if err != nil {
		t.Fatalf("getArtists with %d stalled streams: %v", stalled, err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatalf("reading getArtists: %v", err)
	}
}
