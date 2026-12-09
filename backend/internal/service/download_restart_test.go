package service

import (
	"bytes"
	"context"
	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Equal lengths are not proof of identity; a changed origin must send a whole new file.
func TestResumeNeverSplicesDifferentVersions(t *testing.T) {
	ctx := context.Background()
	for _, saved := range []string{"", `"old"`} {
		t.Run("previous="+saved, func(t *testing.T) {
			ts, task := prepareIntegrityTask(t, 8)
			if err := os.WriteFile(task.Download.LocalPath, []byte("OLD!"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := ts.store.SetDownloadETag(ctx, task, saved); err != nil {
				t.Fatal(err)
			}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if saved == "" && r.Header.Get("Range") != "" {
					t.Error("unverified legacy bytes requested a range")
				}
				if r.Header.Get("If-Range") != saved {
					t.Error("missing source version")
				}
				w.Header().Set("ETag", `"new"`)
				http.ServeContent(w, r, "media", time.Time{}, bytes.NewReader([]byte("NEW!DATA")))
			}))
			defer s.Close()
			err := NewDownloadExecutor(ts, nil, nil, nil).downloadSingle(ctx, task, client.OpenListAccess{}, model.DefaultAppConfig(), s.URL, task.Download.LocalPath)
			got, readErr := os.ReadFile(task.Download.LocalPath)
			if err != nil || readErr != nil || string(got) != "NEW!DATA" {
				t.Fatalf("source generations mixed: %q %v %v", got, err, readErr)
			}
		})
	}
}

func TestOversizedPartialRestartsOnlyOnFullResponse(t *testing.T) {
	for _, ok := range []bool{true, false} {
		t.Run(fmt.Sprint(ok), func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") == "bytes=8-" {
					w.Header().Set("Content-Range", "bytes */3")
					w.WriteHeader(416)
					return
				}
				if r.Header.Get("Range") != "" || !ok {
					w.WriteHeader(503)
					return
				}
				fmt.Fprint(w, "new")
			}))
			defer s.Close()
			fs := newTaskTestStore(t)
			task := model.Task{ID: "restart", Status: model.TaskStatusDownloading}
			task.Source.FileSize = 3
			p := filepath.Join(t.TempDir(), "video")
			task.Download.LocalPath = p
			if err := os.WriteFile(p, []byte("previous"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := fs.SaveTask(task); err != nil {
				t.Fatal(err)
			}
			if err := fs.SetDownloadETag(context.Background(), task, `"old"`); err != nil {
				t.Fatal(err)
			}
			e := NewDownloadExecutor(NewTaskService(fs), nil, nil, nil)
			err := e.downloadSingle(context.Background(), task, client.OpenListAccess{}, model.DefaultAppConfig(), s.URL, p)
			if (err == nil) != ok {
				t.Fatalf("restart: %v", err)
			}
			want := "previous"
			if ok {
				want = "new"
			}
			got, err := os.ReadFile(p)
			if err != nil || string(got) != want {
				t.Fatalf("file %q, err %v", got, err)
			}
		})
	}
}
