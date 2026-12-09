package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
)

// Exercise real HTTP, SQLite checkpoints, retries and save-only recovery. An
// older local offset (even one ahead of storage) is not permission to skip.
func TestGoogleDriveTaskUploadAndSaveRetries(t *testing.T) {
	t.Parallel()
	const size = 1024
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := calls.Add(1)
		switch step {
		case 1:
			var req struct {
				Storage string `json:"file_storage"`
				Size    int    `json:"file_size"`
			}
			if r.Method != "POST" || r.URL.Path != "/api/upload/getUploadToken" || r.Header.Get("Authorization") != "Bearer test-token" ||
				json.NewDecoder(r.Body).Decode(&req) != nil || req.Storage != "google_drive" || req.Size != size {
				t.Error("wrong token request")
			}
			fmt.Fprintf(w, `{"type":"google_drive","file_id":"drive-file","data":{"upload_url":"http://%s/session?signed=test"}}`, r.Host)
		case 2, 3, 4, 5, 6:
			if r.Method != "PUT" || r.URL.RequestURI() != "/session?signed=test" || r.Header.Get("Authorization") != "" {
				t.Error("wrong storage request or leaked Emos credential")
			}
			ranges := map[int32]string{2: "bytes */1024", 3: "bytes 0-1023/1024", 4: "bytes 512-1023/1024", 5: "bytes */1024", 6: "bytes 640-1023/1024"}
			if got := r.Header.Get("Content-Range"); got != ranges[step] {
				t.Errorf("step %d range %q, want %q", step, got, ranges[step])
			}
			_, _ = io.Copy(io.Discard, r.Body)
			switch step {
			case 2:
				w.WriteHeader(308)
			case 3:
				w.Header().Set("Range", "bytes=0-511")
				w.WriteHeader(308)
			case 4:
				w.WriteHeader(400) // Stored part of this PUT before reporting an error.
			case 5:
				w.Header().Set("Range", "bytes=0-639")
				w.WriteHeader(308)
			case 6:
				w.WriteHeader(201)
			}
		case 7, 8:
			var req client.EmosSaveVideoRequest
			if r.Method != "POST" || r.URL.Path != "/api/upload/video/save" || r.Header.Get("Authorization") != "Bearer test-token" ||
				json.NewDecoder(r.Body).Decode(&req) != nil || req.FileID != "drive-file" || req.ItemID == 0 {
				t.Error("wrong save request")
			}
			if step == 7 {
				w.WriteHeader(400)
				return
			}
			fmt.Fprint(w, `{"media_id":"saved"}`)
		default:
			t.Errorf("unexpected request %d %s", step, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer api.Close()
	fs := newTaskTestStore(t)
	cfg, err := fs.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Emos.BaseURL, cfg.Emos.Storage, cfg.Emos.Token = api.URL, "google_drive", "test-token"
	if err := fs.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	ts := NewTaskService(fs)
	id := seedUploadPendingTaskWithFileSize(t, ts, fs, size)
	tuner := NewTuner(nil)
	now := time.Now()
	tuner.ulMeter.Sample(now)
	exec := NewUploadExecutor(ts, client.NewHTTPEmosClient(), nil, tuner)
	ctx := t.Context()
	if err := exec.Execute(ctx, id); err == nil {
		t.Fatal("bad data PUT accepted")
	}
	task, err := ts.GetTask(ctx, id)
	if err != nil || task.Status != model.TaskStatusUploadFailed || task.Upload.UploadedBytes != 512 || task.Upload.SourceModTimeNS == 0 || calls.Load() != 4 {
		t.Fatalf("first checkpoint=%d status=%s calls=%d: %v", task.Upload.UploadedBytes, task.Status, calls.Load(), err)
	}
	if _, err := fs.UpdateTask(id, func(t *model.Task) error { t.Upload.UploadedBytes = 900; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.RetryTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := exec.Execute(ctx, id); err == nil {
		t.Fatal("failed save accepted")
	}
	task, err = ts.GetTask(ctx, id)
	if err != nil || task.Result.ErrorStage != "save" || task.Upload.UploadedBytes != size || calls.Load() != 7 {
		t.Fatalf("failed save: status=%s stage=%s calls=%d: %v", task.Status, task.Result.ErrorStage, calls.Load(), err)
	}
	if err := os.Remove(task.Download.LocalPath); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.RetryTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := exec.Execute(ctx, id); err != nil {
		t.Fatal(err)
	}
	task, err = ts.GetTask(ctx, id)
	if err != nil || task.Status != model.TaskStatusCompleted || task.Upload.MediaID != "saved" || calls.Load() != 8 {
		t.Fatalf("final status=%s calls=%d: %v", task.Status, calls.Load(), err)
	}
	if got := tuner.ulMeter.Sample(now.Add(time.Second)); got != 512+384 {
		t.Fatalf("metered %v bytes including the restored prefix", got)
	}
}

func TestGoogleDriveChangedSourceRequiresFreshSession(t *testing.T) {
	t.Parallel()
	fs := newTaskTestStore(t)
	cfg, err := fs.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Emos.Token = "test-token"
	if err := fs.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	ts := NewTaskService(fs)
	id := seedUploadPendingTask(t, ts, fs)
	task, err := fs.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(task.Download.LocalPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fs.UpdateTask(id, func(task *model.Task) error {
		task.Upload.Storage, task.Upload.UploadType = "google_drive", "google_drive"
		task.Upload.FileID, task.Upload.UploadURL = "old", "https://storage.invalid/old"
		task.Upload.UploadedBytes, task.Upload.SourceModTimeNS = 512, info.ModTime().Add(-time.Minute).UnixNano()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stub := &stubEmosUploadClient{
		tokenResult:    client.EmosUploadTokenResult{FileID: "new", UploadType: "google_drive", UploadURL: "https://storage.invalid/new"},
		uploadProgress: []client.EmosUploadProgress{{TotalBytes: 1024, Restored: true}, {UploadedBytes: 1024, TotalBytes: 1024}},
		saveAttempts:   []stubSaveAttempt{{result: client.EmosSaveVideoResult{MediaID: "saved"}}},
	}
	if err := NewUploadExecutor(ts, stub, nil, nil).Execute(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	task, err = fs.GetTask(id)
	if err != nil || stub.tokenCalls != 1 || task.Upload.FileID != "new" || task.Upload.SourceModTimeNS != info.ModTime().UnixNano() {
		t.Fatalf("reused wrong session or source version: id=%q tokens=%d err=%v", task.Upload.FileID, stub.tokenCalls, err)
	}
}
