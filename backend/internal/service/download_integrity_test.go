package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
)

func prepareIntegrityTask(t *testing.T, scanSize int64) (*TaskService, model.Task) {
	t.Helper()
	fs := newTaskTestStore(t)
	ts := NewTaskService(fs)
	scan := seedTaskTestScan(t, fs)
	scan.Items[0].FileSize = scanSize
	if err := fs.SaveScan(scan); err != nil {
		t.Fatal(err)
	}
	result, err := ts.BatchCreateTasks(context.Background(), BatchCreateTasksRequest{
		ScanSessionID: scan.ID, ItemIDs: []string{"item-confirmed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := ts.GetTask(context.Background(), result.Created[0].TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Download.CompletedBytes != 0 {
		t.Fatalf("queued task already reports downloaded bytes: %d", task.Download.CompletedBytes)
	}
	task, err = ts.PrepareTaskDownload(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return ts, task
}

func TestSingleDownloadIntegrity(t *testing.T) {
	t.Parallel()
	payload := bytes.Repeat([]byte("video-data"), 256)
	for _, tc := range []struct {
		name     string
		scanSize int64
		prefix   int
		mode     string
		wantErr  bool
	}{
		{name: "overestimated scan", scanSize: 8192},
		{name: "underestimated scan", scanSize: 128},
		{name: "unknown length", scanSize: 8192, mode: "unknown"},
		{name: "resume beyond scan size", scanSize: 128, prefix: 512},
		{name: "upstream confirms existing EOF", scanSize: 8192, prefix: len(payload)},
		{name: "ignored range restarts", scanSize: 128, prefix: 512, mode: "ignore-range"},
		{name: "wrong range must not append", scanSize: 8192, prefix: 512, mode: "wrong-range", wantErr: true},
		{name: "wrong 416 is not complete", scanSize: 128, prefix: 512, mode: "wrong-416", wantErr: true},
		{name: "truncated response", scanSize: 128, mode: "truncated", wantErr: true},
		{name: "non-download status", scanSize: 128, mode: "no-content", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("ETag", `"v1"`)
				switch tc.mode {
				case "unknown":
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					_, _ = w.Write(payload)
				case "ignore-range":
					w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
					_, _ = w.Write(payload)
				case "wrong-range":
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(payload)
				case "wrong-416":
					w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(payload)))
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				case "truncated":
					w.Header().Set("Content-Length", fmt.Sprint(len(payload)*2))
					_, _ = w.Write(payload)
				case "no-content":
					w.WriteHeader(http.StatusNoContent)
				default:
					http.ServeContent(w, r, "video.bin", time.Time{}, bytes.NewReader(payload))
				}
			}))
			defer server.Close()

			ts, task := prepareIntegrityTask(t, tc.scanSize)
			if tc.prefix > 0 {
				if err := ts.store.SetDownloadETag(context.Background(), task, `"v1"`); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(task.Download.LocalPath, payload[:tc.prefix], 0600); err != nil {
					t.Fatal(err)
				}
			}
			bus := eventbus.New()
			events := bus.Subscribe()
			defer bus.Unsubscribe(events)
			executor := NewDownloadExecutor(ts, nil, bus, nil)
			err := executor.downloadSingle(context.Background(), task, client.OpenListAccess{}, model.DefaultAppConfig(), server.URL, task.Download.LocalPath)
			if (err != nil) != tc.wantErr {
				t.Fatalf("download error=%v, wantErr=%t", err, tc.wantErr)
			}
			if requests.Load() == 0 {
				t.Fatal("local file was accepted without upstream validation")
			}
			updated, err := ts.GetTask(context.Background(), task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr {
				if updated.Status == model.TaskStatusUploadPending || updated.Download.Status == "complete" {
					t.Fatal("invalid download was marked complete")
				}
				if tc.prefix > 0 {
					got, err := os.ReadFile(task.Download.LocalPath)
					if err != nil || !bytes.Equal(got, payload[:tc.prefix]) {
						t.Fatalf("invalid range response modified local prefix: %v", err)
					}
				}
				return
			}
			got, err := os.ReadFile(task.Download.LocalPath)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("downloaded file differs from upstream: %v", err)
			}
			actual := int64(len(payload))
			if updated.Status != model.TaskStatusUploadPending || updated.Download.TotalBytes != actual ||
				updated.Download.CompletedBytes != actual || updated.Upload.TotalBytes != actual {
				t.Fatalf("incorrect completed task: download=%+v upload=%+v status=%s", updated.Download, updated.Upload, updated.Status)
			}
			if tc.mode == "unknown" {
				if len(events) == 0 {
					t.Fatal("expected streaming progress events")
				}
				for len(events) > 0 {
					event := <-events
					if event.DlTotal != 0 || event.DlProg != 0 {
						t.Fatalf("unknown length invented a total/percentage: %+v", event)
					}
				}
			}
			if ok, size := hasReusableLocalFile(updated); !ok || size != actual {
				t.Fatal("verified file must be reusable despite stale scan size")
			}
			updated, err = ts.PrepareTaskUpload(context.Background(), task.ID, actual)
			if err != nil || updated.Upload.TotalBytes != actual {
				t.Fatalf("upload preparation restored stale total: %d, %v", updated.Upload.TotalBytes, err)
			}
		})
	}
}

func TestMultiDownloadPartialRetryCountsUniqueBytes(t *testing.T) {
	t.Parallel()
	const size = 6 << 20
	const repeated = 1 << 20
	payload := bytes.Repeat([]byte{42}, size)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"test-version"`)
		start, end := parseTestRange(r.Header.Get("Range"))
		if start == 0 && end == size/2-1 && attempts.Add(1) == 1 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", size/2-1, size))
			w.Header().Set("Content-Length", fmt.Sprint(size/2))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:repeated]) // Body fails after progress was counted.
			return
		}
		http.ServeContent(w, r, "video.bin", time.Time{}, bytes.NewReader(payload))
	}))
	defer server.Close()
	ts, task := prepareIntegrityTask(t, size)
	bus := eventbus.New()
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)
	tuner := NewTuner(nil)
	now := time.Now()
	tuner.dlMeter.Sample(now)
	executor := NewDownloadExecutor(ts, nil, bus, tuner)
	if err := executor.downloadMulti(context.Background(), task, client.OpenListAccess{}, model.DefaultAppConfig(), server.URL, task.Download.LocalPath, 2); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected one segment retry, got %d attempts", attempts.Load())
	}
	got, err := os.ReadFile(task.Download.LocalPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	updated, err := ts.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Download.CompletedBytes != size || updated.Download.TotalBytes != size || updated.Upload.TotalBytes != size {
		t.Fatalf("retry inflated persisted counts: download=%+v upload=%+v", updated.Download, updated.Upload)
	}
	var lastDone int64
	for len(events) > 0 {
		event := <-events
		if event.DlDone < lastDone || event.DlDone > size || event.DlTotal != size || event.DlProg > 100 {
			t.Fatalf("invalid progress across retry: %+v (previous=%d)", event, lastDone)
		}
		lastDone = event.DlDone
	}
	if lastDone != size {
		t.Fatalf("missing final progress: %d", lastDone)
	}
	// Traffic includes the repeated bytes, unlike file completion progress.
	if rate := tuner.dlMeter.Sample(now.Add(time.Second)); rate != size+repeated {
		t.Fatalf("meter counted %v bytes, want %d including retransmission", rate, size+repeated)
	}
}

func TestDownloadEventUsesPersistedCheckpointRevision(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write(make([]byte, 512))
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = w.Write(make([]byte, 512))
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ts, task := prepareIntegrityTask(t, 1024)
	task, err := ts.store.UpdateTask(task.ID, func(task *model.Task) error { task.RetryCount = 2; return nil })
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)
	executor := NewDownloadExecutor(ts, nil, bus, nil)
	done := make(chan error, 1)
	go func() {
		done <- executor.downloadSingle(ctx, task, client.OpenListAccess{}, model.DefaultAppConfig(), server.URL, task.Download.LocalPath)
	}()
	select {
	case event := <-events:
		persisted, err := ts.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if event.UpdatedAt != persisted.UpdatedAt.Format(time.RFC3339Nano) || event.RetryCount != 2 || event.DlDone != persisted.Download.CompletedBytes {
			t.Fatalf("event differs from persisted checkpoint: event=%+v task=%+v", event, persisted.Download)
		}
	case <-ctx.Done():
		t.Fatal("no download progress event")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestContainerPathMappingWithoutExecutorInitialization(t *testing.T) {
	t.Setenv("EMOSUP_DOWNLOADS_HOST", "/srv/downloads/")
	t.Setenv("EMOSUP_DOWNLOADS_DIR", "/data/downloads/")
	for input, want := range map[string]string{
		"":                                  "",
		"/srv/downloads":                    "/data/downloads",
		"/srv/downloads/video.mkv":          "/data/downloads/video.mkv",
		"/srv/downloads-extra/video.mkv":    "/srv/downloads-extra/video.mkv",
		"/srv/downloads/../other/video.mkv": "/srv/downloads/../other/video.mkv",
		"/data/downloads/video.mkv":         "/data/downloads/video.mkv",
	} {
		if got := toContainerPath(input); got != want {
			t.Fatalf("map %q = %q, want %q", input, got, want)
		}
	}
}

func TestReusableLocalFileRequiresVerifiedExactSize(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, status string
		total, scan  int64
		want         bool
	}{
		{"verified with overestimated scan", "complete", 512, 4096, true},
		{"verified with underestimated scan", "complete", 512, 128, true},
		{"partial equals scan", "active", 512, 512, false},
		{"unknown total", "complete", 0, 512, false},
		{"file too small", "complete", 1024, 512, false},
		{"file too large", "complete", 256, 512, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "download")
			if err != nil {
				t.Fatal(err)
			}
			if err := file.Truncate(512); err != nil {
				t.Fatal(err)
			}
			file.Close()
			task := model.Task{
				Source:   model.TaskSource{Type: "openlist", FileSize: tc.scan},
				Download: model.TaskDownload{LocalPath: file.Name(), Status: tc.status, TotalBytes: tc.total},
			}
			if ok, _ := hasReusableLocalFile(task); ok != tc.want {
				t.Fatalf("reusable=%t, want %t", ok, tc.want)
			}
		})
	}
}

func TestDownloadCompletionRejectsInvalidOrCanceledTask(t *testing.T) {
	t.Parallel()
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
			ts, task := prepareIntegrityTask(t, 128)
			if err := os.WriteFile(task.Download.LocalPath, make([]byte, 512), 0600); err != nil {
				t.Fatal(err)
			}
			total := int64(1024) // Deliberately mismatches the file.
			if canceled {
				if _, err := ts.CancelTask(context.Background(), task.ID); err != nil {
					t.Fatal(err)
				}
				total = 512 // Even a valid completion cannot revive cancellation.
			}
			if _, err := ts.MarkDownloadCompleted(context.Background(), task.ID, client.DownloadStatus{
				Status: "complete", TotalLength: total, CompletedLength: total,
			}); err == nil {
				t.Fatal("invalid or canceled task was marked complete")
			}
			updated, err := ts.GetTask(context.Background(), task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if updated.Download.Status == "complete" || updated.Status == model.TaskStatusUploadPending {
				t.Fatal("completion was published before validation")
			}
			if canceled && updated.Status != model.TaskStatusCanceled {
				t.Fatalf("cancellation overwritten by %s", updated.Status)
			}
		})
	}
}

func TestDownloadSegmentRejectsInvalidRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, contentRange string
		length             int
	}{
		{"wrong offset", "bytes 0-511/2048", 512},
		{"changed total", "bytes 512-1023/4096", 512},
		{"missing range", "", 512},
		{"wrong length", "bytes 512-1023/2048", 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"v1"`)
				w.Header().Set("Content-Range", tc.contentRange)
				w.Header().Set("Content-Length", fmt.Sprint(tc.length))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(make([]byte, tc.length))
			}))
			defer server.Close()
			file, err := os.CreateTemp(t.TempDir(), "segment")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			executor := &DownloadExecutor{}
			err = executor.downloadSegment(context.Background(), file, client.OpenListAccess{}, model.DefaultAppConfig(), server.URL, 512, 1023, 2048, `"v1"`, 0, nil)
			if err == nil {
				t.Fatal("invalid range response was accepted")
			}
			info, err := file.Stat()
			if err != nil || info.Size() != 0 {
				t.Fatalf("invalid response wrote to file: %v", err)
			}
		})
	}
}
