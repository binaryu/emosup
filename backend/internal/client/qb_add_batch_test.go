package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQBAddRequiresBatchAcknowledgement(t *testing.T) {
	for reply, want := range map[string]int{"Ok.": 2, "Fails.": 0, "<html>login</html>": 0, `{"success_count":0,"pending_count":2,"failure_count":0}`: 2, `{"success_count":0,"pending_count":1,"failure_count":1}`: 1, `{"success_count":1,"pending_count":2,"failure_count":0}`: 0, `{"success_count":0,"pending_count":0,"failure_count":2}`: 0} {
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
			if reply[0] == '{' {
				w.WriteHeader(http.StatusAccepted)
			}
			fmt.Fprint(w, reply)
		}))
		c := NewHTTPQBittorrentClient()
		count, err := c.AddTorrents(context.Background(), QBittorrentAccess{BaseURL: s.URL, Username: "admin", Password: "test"}, []string{"magnet:?xt=one", "magnet:?xt=two"}, "")
		s.Close()
		if (err == nil) != (want > 0) || count != want {
			t.Fatalf("reply %q: %v", reply, err)
		}
	}
}
