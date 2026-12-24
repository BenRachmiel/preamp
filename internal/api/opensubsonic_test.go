package api

import (
	"strings"
	"testing"
)

// Clients look for these fields on every response, errors included, before
// using any OpenSubsonic feature.
func TestResponsesIdentifyAsOpenSubsonic(t *testing.T) {
	srv := testServer(t)
	for path, status := range map[string]string{"/rest/ping?": "ok", "/rest/getSong?": "failed"} {
		resp := getJSON(t, srv, path)
		if resp["status"] != status || resp["openSubsonic"] != true || resp["serverVersion"] != ServerVersion {
			t.Errorf("%s: got %v, want status %s, openSubsonic and serverVersion", path, resp, status)
		}
		xml := get(t, srv, path).Body.String()
		if !strings.Contains(xml, `openSubsonic="true"`) || !strings.Contains(xml, `serverVersion="`+ServerVersion+`"`) {
			t.Errorf("%s: XML lacks the OpenSubsonic attributes: %s", path, xml)
		}
	}
}

func TestExtensionsArePublic(t *testing.T) {
	srv := testServerWithAuth(t, "alice", "secret")
	for _, path := range []string{"/rest/getOpenSubsonicExtensions?", "/rest/getOpenSubsonicExtensions.view?"} {
		if resp := getJSON(t, srv, path); resp["openSubsonicExtensions"] == nil {
			t.Errorf("%s without credentials: %v", path, resp)
		}
	}
	if resp := getJSON(t, srv, "/rest/getArtists?"); resp["status"] != "failed" {
		t.Errorf("getArtists without credentials: status = %v, want failed", resp["status"])
	}
}
