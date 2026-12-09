package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
)

func TestUploadResumeMetersOnlyNewConfirmedBytes(t *testing.T) {
	t.Parallel()
	for _, protocol := range []string{"onedrive", "multipart"} {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()
			const chunk = 1024 * 1024
			const size = 3 * chunk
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
			id := seedUploadPendingTaskWithFileSize(t, ts, fs, size)
			_, err = fs.UpdateTask(id, func(task *model.Task) error {
				task.Upload = model.TaskUpload{
					FileID: "resume-file", UploadURL: "https://upload.example/resume", UploadType: protocol,
					TotalBytes: size, UploadedBytes: chunk, Progress: 100.0 / 3, Status: "pending",
					MultipartSizeMin: chunk, MultipartSizeMax: chunk,
					MultipartPresigns: []model.UploadMultipartPart{
						{Number: 1, UploadURL: "https://upload.example/1"},
						{Number: 2, UploadURL: "https://upload.example/2"},
						{Number: 3, UploadURL: "https://upload.example/3"},
					},
					MultipartParts: []model.UploadMultipartPart{{Number: 1, ETag: "etag-1"}},
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			stub := &stubEmosUploadClient{uploadProgress: []client.EmosUploadProgress{
				{UploadedBytes: chunk, TotalBytes: size, Speed: 1 << 40},
				{UploadedBytes: 2 * chunk, TotalBytes: size, Speed: 1 << 40},
				{UploadedBytes: 2 * chunk, TotalBytes: size, Speed: 1 << 40}, // Duplicate acknowledgement.
				{UploadedBytes: size, TotalBytes: size, Speed: 1 << 40},
			}}
			bus := eventbus.New()
			events := bus.Subscribe()
			defer bus.Unsubscribe(events)
			tuner := NewTuner(nil)
			now := time.Now()
			tuner.ulMeter.Sample(now)
			executor := NewUploadExecutor(ts, stub, bus, tuner)
			if err := executor.Execute(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if got := tuner.ulMeter.Sample(now.Add(time.Second)); got != 2*chunk {
				t.Fatalf("metered bytes=%v, want %d (without resume or duplicate bytes)", got, 2*chunk)
			}
			first := <-events
			if first.UlDone != chunk || first.UlSpeed != 0 || first.UlProg != 100.0/3 {
				t.Fatalf("resume checkpoint was not restored: %+v", first)
			}
			last := first
			for len(events) > 0 {
				last = <-events
				if last.UlDone < first.UlDone || last.UlSpeed >= 1<<40 {
					t.Fatalf("invalid progress or driver speed leaked through: %+v", last)
				}
			}
			if last.UlDone != size || last.UlSpeed != 0 {
				t.Fatalf("missing final confirmed/zero-speed snapshot: %+v", last)
			}
		})
	}
}

// slowAcknowledgementClient holds the first acknowledgement for >5s, then
// holds the next part until the test observes a real nonzero reported speed.
// Network work stays outside the reporter lock in both protocol paths.
type slowAcknowledgementClient struct {
	*stubEmosUploadClient
	release chan struct{}
}

func (c *slowAcknowledgementClient) wait(ctx context.Context, first bool) error {
	if first {
		timer := time.NewTimer(6 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case <-c.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *slowAcknowledgementClient) UploadFile(ctx context.Context, _, _, _ string, _, _ int64, onProgress func(client.EmosUploadProgress) error, _ ...func(int64)) error {
	for i := 1; i <= 2; i++ {
		if err := c.wait(ctx, i == 1); err != nil {
			return err
		}
		if err := onProgress(client.EmosUploadProgress{UploadedBytes: int64(i) << 20, TotalBytes: 2 << 20}); err != nil {
			return err
		}
	}
	return nil
}

func (c *slowAcknowledgementClient) UploadMultipartPartWithProgress(ctx context.Context, part client.EmosMultipartPart, _ string, _, _ int64, _ func(int64)) (string, error) {
	if err := c.wait(ctx, part.Number == 1); err != nil {
		return "", err
	}
	return fmt.Sprintf("etag-%d", part.Number), nil
}

func TestUploadLongAcknowledgementReportsSpeedAndStopsTicker(t *testing.T) {
	t.Parallel()
	for _, protocol := range []string{"onedrive", "multipart"} {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()
			fs := newTaskTestStore(t)
			cfg, err := fs.LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			cfg.Emos.Token = "test-token"
			cfg.Worker.UploadPartConcurrency = 1
			if err := fs.SaveConfig(cfg); err != nil {
				t.Fatal(err)
			}
			ts := NewTaskService(fs)
			id := seedUploadPendingTaskWithFileSize(t, ts, fs, 2<<20)
			stub := &slowAcknowledgementClient{
				stubEmosUploadClient: &stubEmosUploadClient{
					tokenResult: client.EmosUploadTokenResult{
						FileID: "file", UploadType: protocol, UploadURL: "https://upload.example/session",
						MultipartSizeMin: 1 << 20, MultipartSizeMax: 1 << 20,
					},
					presigns: []client.EmosMultipartPart{{Number: 1, UploadURL: "https://upload.example/1"}, {Number: 2, UploadURL: "https://upload.example/2"}},
				},
				release: make(chan struct{}),
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			bus := eventbus.New()
			events := bus.Subscribe()
			defer bus.Unsubscribe(events)
			executor := NewUploadExecutor(ts, stub, bus, nil)
			done := make(chan error, 1)
			go func() { done <- executor.Execute(ctx, id) }()

			var lastDone int64
			observed := false
			for !observed {
				select {
				case event := <-events:
					if event.UlDone < lastDone {
						t.Fatalf("progress regressed: %+v after %d", event, lastDone)
					}
					lastDone = event.UlDone
					if event.UlSpeed > 0 {
						if event.UlDone != 1<<20 || event.UlSpeed > (1<<20)/5 {
							t.Fatalf("long part rate ignored its elapsed interval: %+v", event)
						}
						task, err := ts.GetTask(ctx, id)
						if err != nil || task.Upload.Speed != event.UlSpeed || task.Upload.UploadedBytes != event.UlDone {
							t.Fatalf("DB and SSE disagree: upload=%+v event=%+v err=%v", task.Upload, event, err)
						}
						observed = true
					}
				case err := <-done:
					t.Fatalf("upload ended before nonzero speed was observed: %v", err)
				case <-ctx.Done():
					t.Fatal("long acknowledgement never produced nonzero speed")
				}
			}
			close(stub.release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			var last eventbus.TaskEvent
			for len(events) > 0 {
				last = <-events
			}
			if last.UlDone != 2<<20 || last.UlSpeed != 0 {
				t.Fatalf("missing final zero-speed snapshot: %+v", last)
			}
			select {
			case event := <-events:
				t.Fatalf("ticker published after upload returned: %+v", event)
			case <-time.After(1100 * time.Millisecond):
			}
		})
	}
}

func TestUploadReporterRejectsStaleAttemptWithoutMetering(t *testing.T) {
	t.Parallel()
	fs := newTaskTestStore(t)
	ts := NewTaskService(fs)
	id := seedUploadPendingTask(t, ts, fs)
	task, err := ts.PrepareTaskUpload(context.Background(), id, 1024)
	if err != nil {
		t.Fatal(err)
	}
	tuner := NewTuner(nil)
	now := time.Now()
	tuner.ulMeter.Sample(now)
	p, err := NewUploadExecutor(ts, nil, nil, tuner).startUploadProgress(context.Background(), task, 1024, 512)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if _, err := fs.UpdateTask(id, func(task *model.Task) error {
		task.RetryCount++
		task.Upload.UploadedBytes = 256
		task.Upload.Speed = 123
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.acknowledge(1024, nil); err == nil {
		t.Fatal("stale callback was accepted")
	}
	if err := p.stop(nil); err == nil {
		t.Fatal("reporter lost its write error")
	}
	updated, err := ts.GetTask(context.Background(), id)
	if err != nil || updated.RetryCount != 1 || updated.Upload.UploadedBytes != 256 || updated.Upload.Speed != 123 {
		t.Fatalf("old reporter changed the new attempt: %+v, %v", updated.Upload, err)
	}
	if got := tuner.ulMeter.Sample(now.Add(time.Second)); got != 0 {
		t.Fatalf("rejected attempt was metered: %v", got)
	}
}

func TestUploadReporterWithoutEventBusKeepsCheckpointOnFailure(t *testing.T) {
	t.Parallel()
	fs := newTaskTestStore(t)
	ts := NewTaskService(fs)
	id := seedUploadPendingTask(t, ts, fs)
	task, err := ts.PrepareTaskUpload(context.Background(), id, 1024)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewUploadExecutor(ts, nil, nil, nil).startUploadProgress(context.Background(), task, 1024, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if err := p.acknowledge(512, &model.UploadMultipartPart{Number: 1, ETag: "etag-1"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // Exercise the ticker with no SSE bus.
	failure := errors.New("upstream failed")
	if err := p.stop(failure); !errors.Is(err, failure) {
		t.Fatalf("upload failure was lost: %v", err)
	}
	updated, err := ts.GetTask(context.Background(), id)
	if err != nil || updated.Upload.UploadedBytes != 512 || updated.Upload.Speed != 0 || len(updated.Upload.MultipartParts) != 1 {
		t.Fatalf("failed upload lost its confirmed checkpoint: %+v, %v", updated.Upload, err)
	}
}
