package service

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
)

func TestExpiredSessionRetryRenewsUploadButSaveRetryNeedsNoLocalFile(t *testing.T) {
	fs := newTaskTestStore(t)
	ts := NewTaskService(fs)
	ctx := context.Background()
	id := seedUploadPendingTask(t, ts, fs)
	task, err := fs.UpdateTask(id, func(t *model.Task) error {
		t.Status = model.TaskStatusUploading
		t.Upload.FileID = "expired"
		t.Upload.UploadType = "r2"
		t.Upload.UploadURL = "https://storage.invalid/expired"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ts.MarkUploadFailedWithDetails(ctx, id, "upload", uploadFailureCode(client.ErrUploadSessionExpired, "other"), "expired"); err != nil {
		t.Fatal(err)
	}
	task, err = ts.RetryTask(ctx, id)
	if err != nil || task.Status != model.TaskStatusUploadPending || task.Upload.FileID != "" || task.Upload.UploadURL != "" {
		t.Fatalf("expired session reused: %+v %v", task.Upload, err)
	}
	_, err = fs.UpdateTask(id, func(t *model.Task) error {
		t.Status = model.TaskStatusSaving
		t.Upload.FileID = "already-uploaded"
		t.Upload.UploadedBytes = t.Upload.TotalBytes
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ts.MarkUploadFailedWithDetails(ctx, id, "save", "save_wait_timeout", "not ready"); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(task.Download.LocalPath); err != nil {
		t.Fatal(err)
	}
	task, err = ts.RetryTask(ctx, id)
	if err != nil || task.Status != model.TaskStatusSaving || task.Upload.FileID != "already-uploaded" {
		t.Fatalf("save retry discarded remote file: %+v %v", task.Upload, err)
	}
	if _, err = ts.CancelTask(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err = ts.MarkUploadCompleted(ctx, id, "late"); err == nil {
		t.Fatal("late save overwrote cancellation")
	}
	if _, err = ts.MarkUploadFailed(ctx, id, "late"); err == nil {
		t.Fatal("late failure overwrote cancellation")
	}
}

func TestUploadSpeedIsLiveBeforeObjectAcknowledgement(t *testing.T) {
	t.Parallel()
	fs := newTaskTestStore(t)
	ts := NewTaskService(fs)
	id := seedUploadPendingTask(t, ts, fs)
	ctx := context.Background()
	task, err := ts.PrepareTaskUpload(ctx, id, 1024)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)
	p, err := NewUploadExecutor(ts, nil, bus, nil).startUploadProgress(ctx, task, 1024, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	p.recordSent(512)
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.UlDone != 0 {
				t.Fatal("transport reads became resumable bytes")
			}
			if ev.UlSpeed > 0 {
				if err := p.stop(errors.New("PUT rejected")); err == nil {
					t.Fatal("rejected upload succeeded")
				}
				got, err := fs.GetTask(id)
				if err != nil || got.Upload.UploadedBytes != 0 || got.Upload.Speed != 0 {
					t.Fatalf("bad failure checkpoint: %+v %v", got.Upload, err)
				}
				return
			}
		case <-timeout:
			t.Fatal("stalled at zero until final PUT confirmation")
		}
	}
}
