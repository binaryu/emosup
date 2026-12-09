package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"emosup/backend/internal/client"
	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
	"emosup/backend/internal/utils"
)

// uploadProgress owns one upload attempt's confirmed bytes and reporting.
// PUTs run outside mu; acknowledgements, checkpoints and ticks are serialized
// so an older snapshot cannot overwrite a newer one or precede its checkpoint.
// Report body bytes handed to HTTP (including retries) as transfer speed.
// Only successful upstream acknowledgements advance progress or the tuner.
type uploadProgress struct {
	mu        sync.Mutex
	executor  *UploadExecutor
	parent    context.Context
	ctx       context.Context
	cancel    context.CancelFunc
	stopped   chan struct{}
	taskID    string
	retry     int
	total     int64
	confirmed int64
	initial   int64
	sent      atomic.Int64
	sampled   int64
	speed     int64
	tracker   *utils.SpeedTracker
	err       error
}

func (e *UploadExecutor) startUploadProgress(ctx context.Context, task model.Task, total, initial int64) (*uploadProgress, error) {
	if total <= 0 || initial < 0 || initial > total {
		return nil, fmt.Errorf("invalid upload byte counts: completed=%d total=%d", initial, total)
	}
	runCtx, cancel := context.WithCancel(ctx)
	p := &uploadProgress{
		executor: e, parent: ctx, ctx: runCtx, cancel: cancel, stopped: make(chan struct{}),
		taskID: task.ID, retry: task.RetryCount, total: total, confirmed: initial, initial: initial,
		tracker: utils.NewSpeedTracker(),
	}
	// Restore the confirmed checkpoint without crediting historical bytes to
	// this attempt's speed or the auto-tuner. Initialize after token refresh.
	if err := p.persistAndPublish(); err != nil {
		cancel()
		return nil, err
	}
	p.tracker.Sample(0, time.Now())
	go func() {
		defer close(p.stopped)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-p.ctx.Done():
				return
			case <-ticker.C:
				p.mu.Lock()
				if p.ctx.Err() == nil {
					now := time.Now()
					transferred := max(p.sent.Load(), p.confirmed-p.initial)
					if transferred > p.sampled {
						p.speed = p.tracker.Sample(transferred, now)
						p.sampled = transferred
					} else {
						// Do not consume the acknowledgement interval on idle ticks.
						p.speed = p.tracker.SpeedAt(now)
					}
					if err := p.persistAndPublish(); err != nil {
						p.fail(err)
					}
				}
				p.mu.Unlock()
			}
		}
	}()
	return p, nil
}

// restore uses the remote session's initial offset, even if it is behind the
// local checkpoint. Previously stored bytes are not this attempt's traffic.
func (p *uploadProgress) restore(n int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if n < 0 || n > p.total || p.sent.Load() != 0 {
		return p.fail(fmt.Errorf("invalid initial upload checkpoint: %d/%d", n, p.total))
	}
	p.confirmed, p.initial = n, n
	if err := p.persistAndPublish(); err != nil {
		return p.fail(err)
	}
	return nil
}

func (p *uploadProgress) recordSent(n int64) {
	if n > 0 {
		p.sent.Add(n)
	}
}

func (p *uploadProgress) snapshot() client.EmosUploadProgress {
	return client.EmosUploadProgress{UploadedBytes: p.confirmed, TotalBytes: p.total, Speed: p.speed}
}

// acknowledge persists each successful chunk immediately, including its ETag.
// Multipart callers supply a delta; sequential callers supply the cumulative
// confirmed offset. Neither path counts a transport read or a rejected retry.
func (p *uploadProgress) acknowledge(bytes int64, part *model.UploadMultipartPart) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	next := bytes
	if part != nil {
		if bytes <= 0 || bytes > p.total-p.confirmed {
			return p.fail(fmt.Errorf("invalid multipart acknowledgement size %d", bytes))
		}
		next = p.confirmed + bytes
	}
	if next < p.confirmed || next > p.total {
		return p.fail(fmt.Errorf("invalid upload acknowledgement: completed=%d previous=%d total=%d", next, p.confirmed, p.total))
	}
	progress := p.snapshot()
	progress.UploadedBytes = next
	var err error
	if part == nil {
		_, err = p.executor.taskService.SyncUploadProgress(p.ctx, p.taskID, p.retry, progress)
	} else {
		_, err = p.executor.taskService.RecordMultipartPart(p.ctx, p.taskID, p.retry, *part, progress)
	}
	if err != nil {
		return p.fail(err)
	}
	if p.executor.tuner != nil && next > p.confirmed {
		p.executor.tuner.RecordUploadBytes(next - p.confirmed)
	}
	p.confirmed = next
	return nil
}

func (p *uploadProgress) persistAndPublish() error {
	progress := p.snapshot()
	updated, err := p.executor.taskService.SyncUploadProgress(p.parent, p.taskID, p.retry, progress)
	if err != nil {
		return err
	}
	if p.executor.eventBus != nil {
		p.executor.eventBus.Publish(eventbus.TaskEvent{
			TaskID: p.taskID, Status: "uploading", RetryCount: p.retry, UpdatedAt: updated.UpdatedAt.UTC().Format(time.RFC3339Nano),
			UlDone: p.confirmed, UlTotal: p.total,
			UlProg: calculateProgress(p.confirmed, p.total), UlSpeed: p.speed,
		})
	}
	return nil
}

func (p *uploadProgress) fail(err error) error {
	if p.err == nil {
		p.err = err
	}
	p.cancel()
	return p.err
}

func (p *uploadProgress) close() {
	p.cancel()
	<-p.stopped
}

// stop joins the ticker before the executor changes phase. The final zero
// speed reaches both DB and SSE, including failures with a partial checkpoint.
func (p *uploadProgress) stop(uploadErr error) error {
	p.close()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	if p.parent.Err() != nil {
		return p.parent.Err()
	}
	p.speed = 0
	if err := p.persistAndPublish(); err != nil {
		return err
	}
	if uploadErr == nil && p.confirmed != p.total {
		return fmt.Errorf("upload ended before all bytes were confirmed: %d/%d", p.confirmed, p.total)
	}
	return uploadErr
}
