package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

var qbTestHash = strings.Repeat("a", 40)

func qbTestLogin(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session", Path: "/"})
	fmt.Fprint(w, "Ok.")
}

func TestQBCompatibility(t *testing.T) {
	for _, major := range []int{4, 5} {
		t.Run(fmt.Sprint(major), func(t *testing.T) {
			var logins, versions atomic.Int32
			var actions []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				endpoint := strings.TrimPrefix(r.URL.Path, "/qb/api/v2/")
				if endpoint == "auth/login" {
					logins.Add(1)
					if r.Method != "POST" || r.FormValue("username") != "admin" || r.FormValue("password") != "secret" {
						t.Error("invalid login")
					}
					qbTestLogin(w, r)
					return
				}
				if cookie, err := r.Cookie("SID"); err != nil || cookie.Value != "session" {
					t.Error("missing SID")
				}
				switch endpoint {
				case "app/version":
					versions.Add(1)
					if r.Method != "GET" {
						t.Error("version must use GET")
					}
					fmt.Fprintf(w, "v%d.1.0", major)
				case "torrents/info", "torrents/files":
					if r.Method != "GET" {
						t.Error("reads must use GET")
					}
					if endpoint == "torrents/files" && r.URL.Query().Get("hash") != qbTestHash {
						t.Error("file hash")
					}
					fmt.Fprint(w, "[]")
				case "torrents/add":
					if r.Method != "POST" {
						t.Error("add must use POST")
					}
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Error(err)
						return
					}
					defer r.MultipartForm.RemoveAll()
					values := r.MultipartForm.Value["urls"]
					if len(values) != 1 || values[0] != "magnet:?xt=one\nhttps://example.org/two" {
						t.Errorf("urls: %v", values)
					}
					if r.FormValue("savepath") != "/remote/path" {
						t.Error("savepath changed")
					}
					fmt.Fprint(w, "Ok.")
				default:
					if r.Method != "POST" {
						t.Error("actions must use POST")
					}
					actions = append(actions, endpoint)
					if r.FormValue("hashes") != qbTestHash+"|"+strings.Repeat("b", 64) {
						t.Error("hash normalization/deduplication")
					}
					if endpoint == "torrents/delete" && r.FormValue("deleteFiles") != "false" {
						t.Error("deleteFiles")
					}
				}
			}))
			defer server.Close()
			c := NewHTTPQBittorrentClient()
			a := QBittorrentAccess{server.URL + "/qb", "admin", "secret"}
			ctx := context.Background()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			check(c.Login(ctx, a))
			check(c.Login(ctx, a))
			_, err := c.Torrents(ctx, a)
			check(err)
			_, err = c.TorrentFiles(ctx, a, strings.ToUpper(qbTestHash))
			check(err)
			count, addErr := c.AddTorrents(ctx, a, []string{" magnet:?xt=one ", "", "https://example.org/two"}, "/remote/path")
			check(addErr)
			if count != 2 {
				t.Fatalf("submitted %d links", count)
			}
			hashes := []string{qbTestHash, strings.ToUpper(qbTestHash), strings.Repeat("B", 64)}
			check(c.Pause(ctx, a, hashes))
			check(c.Resume(ctx, a, hashes))
			check(c.Delete(ctx, a, hashes, false))
			want := "torrents/pause,torrents/resume,torrents/delete"
			if major == 5 {
				want = "torrents/stop,torrents/start,torrents/delete"
			}
			if strings.Join(actions, ",") != want {
				t.Errorf("actions %v", actions)
			}
			if logins.Load() != 1 || versions.Load() != 2 {
				t.Errorf("logins=%d versions=%d", logins.Load(), versions.Load())
			}
		})
	}
}

func TestQBDetectsExternalVersionUpgrade(t *testing.T) {
	var major atomic.Int32
	major.Store(4)
	actions := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch endpoint := strings.TrimPrefix(r.URL.Path, "/api/v2/"); endpoint {
		case "auth/login":
			qbTestLogin(w, r)
		case "app/version":
			fmt.Fprintf(w, "v%d.1.0", major.Load())
		default:
			actions <- endpoint
		}
	}))
	defer server.Close()
	c := NewHTTPQBittorrentClient()
	a := QBittorrentAccess{server.URL, "admin", "secret"}
	if err := c.Pause(context.Background(), a, []string{qbTestHash}); err != nil {
		t.Fatal(err)
	}
	major.Store(5)
	if err := c.Pause(context.Background(), a, []string{qbTestHash}); err != nil {
		t.Fatal(err)
	}
	if first, second := <-actions, <-actions; first != "torrents/pause" || second != "torrents/stop" {
		t.Fatalf("stale version after upgrade: %s, %s", first, second)
	}
}

func TestQBAuthRetry(t *testing.T) {
	for _, status := range []int{401, 403, 500} {
		for _, persistent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/%t", status, persistent), func(t *testing.T) {
				var logins, writes atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "auth/login") {
						logins.Add(1)
						qbTestLogin(w, r)
						return
					}
					n := writes.Add(1)
					if n == 1 || persistent {
						w.WriteHeader(status)
						return
					}
				}))
				defer server.Close()
				c := NewHTTPQBittorrentClient()
				a := QBittorrentAccess{server.URL, "admin", "secret"}
				err := c.Delete(context.Background(), a, []string{qbTestHash}, true)
				retry := status == 401 || status == 403
				want := int32(1)
				if retry {
					want = 2
				}
				if writes.Load() != want || logins.Load() != want {
					t.Fatalf("writes=%d logins=%d", writes.Load(), logins.Load())
				}
				if (err != nil) != (persistent || !retry) {
					t.Errorf("error=%v", err)
				}
			})
		}
	}
}

func TestQBSessionChangesAndConcurrency(t *testing.T) {
	var logins atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "auth/login") {
			logins.Add(1)
			if _, err := r.Cookie("SID"); err == nil {
				t.Error("old SID sent on login")
			}
			qbTestLogin(w, r)
			return
		}
		fmt.Fprint(w, "[]")
	})
	s1 := httptest.NewServer(handler)
	defer s1.Close()
	s2 := httptest.NewServer(handler)
	defer s2.Close()
	c := NewHTTPQBittorrentClient()
	a := QBittorrentAccess{s1.URL, "admin", "secret"}
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Torrents(ctx, a); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if logins.Load() != 1 {
		t.Fatal("concurrent login not reused")
	}
	for _, next := range []QBittorrentAccess{{s1.URL, "admin", "new"}, {s1.URL, "other", "new"}, {s2.URL, "other", "new"}, {s2.URL + "/proxy", "other", "new"}} {
		if _, err := c.Torrents(ctx, next); err != nil {
			t.Fatal(err)
		}
	}
	if logins.Load() != 5 {
		t.Fatalf("logins=%d", logins.Load())
	}
}

func TestQBNetworkFailureDoesNotRepeatWrite(t *testing.T) {
	for _, action := range []string{"add", "delete", "pause", "resume"} {
		t.Run(action, func(t *testing.T) {
			var writes, logins atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "auth/login") {
					logins.Add(1)
					qbTestLogin(w, r)
					return
				}
				if strings.HasSuffix(r.URL.Path, "app/version") {
					fmt.Fprint(w, "v5.0.0")
					return
				}
				io.Copy(io.Discard, r.Body)
				writes.Add(1)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			}))
			defer s.Close()
			c := NewHTTPQBittorrentClient()
			a := QBittorrentAccess{s.URL, "admin", "secret"}
			ctx := context.Background()
			var err error
			switch action {
			case "add":
				_, err = c.AddTorrents(ctx, a, []string{"magnet:?xt=test"}, "")
			case "delete":
				err = c.Delete(ctx, a, []string{qbTestHash}, false)
			case "pause":
				err = c.Pause(ctx, a, []string{qbTestHash})
			case "resume":
				err = c.Resume(ctx, a, []string{qbTestHash})
			}
			if err == nil || writes.Load() != 1 || logins.Load() != 1 {
				t.Fatalf("err=%v writes=%d logins=%d", err, writes.Load(), logins.Load())
			}
		})
	}
}

func TestQBValidationAndSecretSafety(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); fmt.Fprint(w, "secret") }))
	defer s.Close()
	c := NewHTTPQBittorrentClient()
	a := QBittorrentAccess{s.URL, "admin", "secret"}
	ctx := context.Background()
	for _, hash := range []string{"", "all", "ALL", qbTestHash + "|all", strings.Repeat("g", 40), strings.Repeat("a", 39), strings.Repeat("a", 65), " " + qbTestHash, qbTestHash + "\n"} {
		for _, err := range []error{c.Pause(ctx, a, []string{hash}), c.Resume(ctx, a, []string{hash}), c.Delete(ctx, a, []string{hash}, true)} {
			if err == nil {
				t.Errorf("accepted hash %q", hash)
			}
		}
		if _, err := c.TorrentFiles(ctx, a, hash); err == nil {
			t.Errorf("accepted file hash %q", hash)
		}
	}
	if err := c.Delete(ctx, a, nil, true); err == nil {
		t.Error("accepted empty hashes")
	}
	for _, base := range []string{"", "://secret", "ftp://example.org", "http:///path", "http://admin:secret@example.org", s.URL + "?password=secret", s.URL + "#secret", "http://localhost:99999"} {
		bad := a
		bad.BaseURL = base
		if err := c.Login(ctx, bad); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("unsafe validation error %v", err)
		}
	}
	for _, bad := range []QBittorrentAccess{{s.URL, "", "secret"}, {s.URL, "admin", ""}} {
		if err := c.Login(ctx, bad); err == nil {
			t.Error("accepted missing credentials")
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid input reached server")
	}
	if err := c.Login(ctx, a); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("unsafe login error %v", err)
	}
}

func TestQBNoRedirectOrMissingSID(t *testing.T) {
	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Add(1) }))
	defer target.Close()
	for _, redirect := range []bool{false, true} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if redirect {
				http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
				return
			}
			fmt.Fprint(w, "Ok.")
		}))
		c := NewHTTPQBittorrentClient()
		if err := c.Login(context.Background(), QBittorrentAccess{s.URL, "admin", "secret"}); err == nil {
			t.Error("expected failed login")
		}
		s.Close()
	}
	if forwarded.Load() != 0 {
		t.Fatal("credentials forwarded")
	}
}
