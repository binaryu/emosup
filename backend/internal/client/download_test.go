package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDownloadCredentialsBoundToOriginAcrossRedirects(t *testing.T) {
	origin := "https://openlist.example:8443"
	access := OpenListAccess{BaseURL: origin, Token: "test"}
	first := httptest.NewRequest(http.MethodGet, origin+"/d/file", nil)
	if !ApplyOpenListDownloadHeaders(first, access) || first.Header.Get("Authorization") == "" {
		t.Fatal("original request needs auth")
	}
	for _, target := range []string{"https://cdn.example/file", "http://openlist.example:8443/file", "https://openlist.example:9443/file"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if ApplyOpenListDownloadHeaders(req, access) {
			t.Fatal("CDN given original credentials")
		}
		req.Header = first.Header.Clone()
		if err := DownloadRedirect(req, []*http.Request{first}); err != nil {
			t.Fatal(err)
		}
		if req.Header.Get("Authorization") != "" || req.Header.Get("Referer") != "" {
			t.Fatal("cross-origin headers leaked")
		}
		back := httptest.NewRequest(http.MethodGet, origin+"/finish", nil)
		back.Header = first.Header.Clone()
		if err := DownloadRedirect(back, []*http.Request{first, req}); err != nil || back.Header.Get("Authorization") != "" {
			t.Fatal("redirect chain restored credentials")
		}
	}
}
