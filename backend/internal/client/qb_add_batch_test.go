package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQBAddRequiresBatchAcknowledgement(t *testing.T) {
	for _, reply := range []string{"Ok.", "Fails.", "<html>login</html>"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/auth/login" {
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session", Path: "/"})
				fmt.Fprint(w, "Ok.")
				return
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			if urls := r.MultipartForm.Value["urls"]; len(urls) != 1 || urls[0] != "magnet:?xt=one\nmagnet:?xt=two" {
				t.Errorf("unexpected urls: %v", urls)
			}
			fmt.Fprint(w, reply)
		}))
		c := NewHTTPQBittorrentClient()
		err := c.AddTorrents(context.Background(), QBittorrentAccess{BaseURL: s.URL, Username: "admin", Password: "test"}, []string{"magnet:?xt=one", "magnet:?xt=two"}, "")
		s.Close()
		if (err == nil) != (reply == "Ok.") {
			t.Fatalf("reply %q: %v", reply, err)
		}
	}
}
