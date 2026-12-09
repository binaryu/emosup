package service

import (
	"context"
	"sync"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
	"emosup/backend/internal/utils"
)

// snapshot returns unique file bytes and bytes received during this attempt.
// One clock drives both transfer modes, even when Read is blocked or SSE is off.
func (e *DownloadExecutor) startDownloadProgress(ctx context.Context, task model.Task, total int64, snapshot func() (int64, int64), abort context.CancelFunc) func() error {
	tracker := utils.NewSpeedTracker()
	tracker.Sample(0, time.Now())
	var metered int64
	publish := func(final bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		done, received := snapshot()
		speed := tracker.Sample(received, time.Now())
		if final {
			speed = 0
		}
		t, err := e.taskService.SyncDownloadStatus(ctx, task.ID, client.DownloadStatus{Status: "active", TotalLength: total, CompletedLength: done, DownloadSpeed: speed})
		if err != nil {
			return err
		}
		if e.tuner != nil && received > metered {
			e.tuner.RecordDownloadBytes(received - metered)
			metered = received
		}
		if e.eventBus != nil {
			e.eventBus.Publish(eventbus.TaskEvent{TaskID: t.ID, Status: "downloading", RetryCount: t.RetryCount, UpdatedAt: t.UpdatedAt.UTC().Format(time.RFC3339Nano), DlProg: t.Download.Progress, DlSpeed: speed, DlDone: done, DlTotal: total})
		}
		return nil
	}
	stop, joined := make(chan struct{}), make(chan struct{})
	var result error
	go func() {
		defer close(joined)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			if result = publish(false); result != nil {
				abort()
				return
			}
			select {
			case <-ctx.Done():
				result = ctx.Err()
				return
			case <-stop:
				result = publish(true)
				return
			case <-ticker.C:
			}
		}
	}()
	return sync.OnceValue(func() error { close(stop); <-joined; return result })
}
