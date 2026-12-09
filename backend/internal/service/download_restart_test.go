package service

import (
	"context"
	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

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
