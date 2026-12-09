package scheduler

import (
	"context"
	"log"
	"math"
	"sync"
	"syscall"
	"time"

	"emosup/backend/internal/eventbus"
	"emosup/backend/internal/model"
	"emosup/backend/internal/service"
)

type RuntimeStatus struct {
	SchedulerRunning bool       `json:"scheduler_running"`
	CurrentTaskIDs   []string   `json:"current_task_ids"`
	CurrentStage     string     `json:"current_stage"`
	MaxConcurrency   int        `json:"max_concurrency"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
}

type Manager struct {
	taskService      *service.TaskService
	downloadExecutor *service.DownloadExecutor
	uploadExecutor   *service.UploadExecutor
	pollInterval     time.Duration
	maxConcurrency   int
	eventBus         *eventbus.Bus
	tuner            *service.Tuner

	workers      sync.WaitGroup
	mu           sync.RWMutex
	running      bool
	activeTasks  map[string]string // taskID -> stage
	startedAt    *time.Time
	lastRecovery RecoverySummary
}

func NewManager(
	taskService *service.TaskService,
	downloadExecutor *service.DownloadExecutor,
	uploadExecutor *service.UploadExecutor,
	pollInterval time.Duration,
	maxConcurrency int,
	eventBus *eventbus.Bus,
	tuner *service.Tuner,
) *Manager {
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	if maxConcurrency <= 0 {
		maxConcurrency = 1
	}

	return &Manager{
		taskService:      taskService,
		downloadExecutor: downloadExecutor,
		uploadExecutor:   uploadExecutor,
		pollInterval:     pollInterval,
		maxConcurrency:   maxConcurrency,
		eventBus:         eventBus,
		tuner:            tuner,
		activeTasks:      make(map[string]string),
	}
}

// downloadCeiling returns how many download tasks may run in parallel: the
// user cap, raised by the auto-tuner based on measured bandwidth. The number
// actually started is further gated by free disk space in tick(), so raising
// this can never fill the disk.
func (m *Manager) downloadCeiling() int {
	ceiling := m.maxConcurrency
	if m.tuner != nil {
		if snap := m.tuner.Snapshot(); snap.Enabled {
			ceiling = max(ceiling, snap.DownloadConcurrency)
		}
	}
	return ceiling
}

// uploadCeiling returns how many upload tasks may run in parallel: the user
// cap, raised by the auto-tuner. Uploads are bandwidth-bound (they free disk
// as they complete), so raising them is safe.
func (m *Manager) uploadCeiling() int {
	ceiling := m.maxConcurrency
	if m.tuner != nil {
		if snap := m.tuner.Snapshot(); snap.Enabled {
			ceiling = max(ceiling, snap.UploadConcurrency)
		}
	}
	return ceiling
}

// downloadDiskHeadroom keeps this much free space untouched by downloads.
const downloadDiskHeadroom = int64(5e9)

// taskDiskBytes returns the expected full on-disk footprint of a task; 0 when
// the size is unknown (the per-task download guard still applies then).
func taskDiskBytes(task model.Task) int64 {
	if task.Download.TotalBytes > 0 {
		return task.Download.TotalBytes
	}
	if task.Download.CompletedBytes > 0 {
		return task.Download.CompletedBytes
	}
	return task.Source.FileSize
}

// taskRemainingBytes returns how many more bytes a task will still write to
// disk. Files that are fully written (parked, uploading, kept) return 0 —
// their bytes are already reflected in statfs free space, so counting them
// again would double-count and stall new downloads.
func taskRemainingBytes(task model.Task) int64 {
	size := task.Download.TotalBytes
	if size <= 0 {
		size = task.Source.FileSize
	}
	if size <= 0 {
		return 0
	}
	done := task.Download.CompletedBytes
	if done >= size {
		return 0
	}
	return size - done
}

// diskAllowsDownload reports whether free disk can hold the next file on top
// of the bytes still to be written by in-flight downloads, keeping
// downloadDiskHeadroom free. Bytes already on disk are excluded from
// committed because statfs free already accounts for them.
func diskAllowsDownload(free, committed, next int64) bool {
	return committed >= 0 && next >= 0 && free >= downloadDiskHeadroom && committed <= free-downloadDiskHeadroom && next <= free-downloadDiskHeadroom-committed
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (m *Manager) Start(ctx context.Context) {
	m.setRunning(true)
	defer m.setRunning(false)
	defer m.workers.Wait()

	log.Printf("scheduler started with poll interval %s", m.pollInterval)
	summary, err := m.recover(ctx)
	if err != nil {
		log.Printf("scheduler recovery failed: %v", err)
	} else {
		m.setRecoverySummary(summary)
		log.Printf("scheduler recovery summary: %+v", summary)
	}

	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("scheduler stopped")
			return
		case <-ticker.C:
			if err := m.tick(ctx); err != nil {
				log.Printf("scheduler tick failed: %v", err)
			}
		}
	}
}

func (m *Manager) RuntimeStatus() RuntimeStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	taskIDs := make([]string, 0, len(m.activeTasks))
	for id := range m.activeTasks {
		taskIDs = append(taskIDs, id)
	}

	return RuntimeStatus{
		SchedulerRunning: m.running,
		CurrentTaskIDs:   taskIDs,
		MaxConcurrency:   m.maxConcurrency,
		StartedAt:        m.startedAt,
	}
}

func (m *Manager) RecoverySummary() RecoverySummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.lastRecovery
}

func (m *Manager) tick(ctx context.Context) error {
	// Dynamically read max concurrency from config so changes take effect without restart
	cfg, err := m.taskService.LoadConfig(ctx)
	if err != nil {
		log.Printf("scheduler failed to load config: %v", err)
		return err
	}
	maxConc := cfg.Worker.MaxConcurrency
	if maxConc <= 0 {
		maxConc = 1
	}

	m.mu.Lock()
	m.maxConcurrency = maxConc
	activeIDs := make(map[string]struct{}, len(m.activeTasks))
	dlActive, ulActive := 0, 0
	for id, stage := range m.activeTasks {
		activeIDs[id] = struct{}{}
		switch stage {
		case "download":
			dlActive++
		default:
			ulActive++
		}
	}
	m.mu.Unlock()

	// Use one lightweight ordered snapshot for both pools and disk admission.
	tasks, err := m.taskService.SchedulingTasks(ctx)
	if err != nil {
		return err
	}
	ulCeiling, dlCeiling := m.uploadCeiling(), m.downloadCeiling()
	var committed int64
	for _, t := range tasks {
		if _, ok := activeIDs[t.ID]; ok && (t.Status == model.TaskStatusDownloading || t.Status == model.TaskStatusQueued) {
			committed += min(taskRemainingBytes(t), math.MaxInt64-committed)
		}
	}
	var free int64 = -1
	if dlActive < dlCeiling {
		free = m.freeDiskBytes(cfg.Download.Dir)
	}
	for _, t := range tasks {
		if t.Paused {
			continue
		}
		if _, active := activeIDs[t.ID]; active {
			continue
		}
		switch t.Status {
		case model.TaskStatusSaving, model.TaskStatusUploadPending:
			if ulActive >= ulCeiling {
				continue
			}
			m.startTask(ctx, t)
			ulActive++
		case model.TaskStatusQueued:
			next := taskDiskBytes(t)
			if dlActive >= dlCeiling || (free >= 0 && !diskAllowsDownload(free, committed, next)) {
				continue
			}
			m.startTask(ctx, t)
			committed += min(next, math.MaxInt64-committed)
			dlActive++
		}
	}
	return nil
}

// freeDiskBytes returns free bytes in dir; -1 when it cannot be measured
// (empty dir or statfs error), which disables the download admission gate.
func (m *Manager) freeDiskBytes(dir string) int64 {
	if dir == "" {
		return -1
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		log.Printf("scheduler disk check failed: dir=%s err=%v", dir, err)
		return -1
	}
	return int64(stat.Bavail) * int64(stat.Bsize)
}

func (m *Manager) recover(ctx context.Context) (RecoverySummary, error) {
	log.Println("recovery started")
	defer log.Println("recovery completed")

	tasks, err := m.taskService.ListAllTasks(ctx)
	if err != nil {
		return RecoverySummary{}, err
	}

	summary := RecoverySummary{Total: len(tasks)}

	for _, task := range tasks {
		log.Printf("task recovery begin: task=%s status=%s", task.ID, task.Status)
		switch task.Status {
		case model.TaskStatusQueued:
			summary.Queued++
		case model.TaskStatusDownloading:
			shouldResume, recoverErr := m.downloadExecutor.RecoverTask(ctx, task)
			if recoverErr != nil {
				summary.DownloadingFailed++
				return summary, recoverErr
			}
			if shouldResume {
				summary.DownloadingRecovered++
			}
		case model.TaskStatusDownloadCompleted:
			if _, err := m.downloadExecutor.RecoverTask(ctx, task); err != nil {
				return summary, err
			}
			summary.DownloadCompleted++
		case model.TaskStatusUploading:
			if _, err := m.taskService.RecoverInterruptedUpload(ctx, task.ID); err != nil {
				return summary, err
			}
			summary.UploadingFailed++
		case model.TaskStatusSaving:
			if _, err := m.taskService.RecoverSavingTask(ctx, task.ID); err != nil {
				summary.SavingFailed++
				return summary, err
			}
			summary.SavingResumed++
		case model.TaskStatusUploadPending:
			summary.UploadPending++
		}
		log.Printf("task recovery result: task=%s status=%s", task.ID, task.Status)
	}

	// Recovery only normalizes persisted state. The regular tick admits all
	// recovered tasks using the same pause, concurrency and disk guards.
	return summary, nil
}

func (m *Manager) startTask(ctx context.Context, task model.Task) {
	stage := stageFromStatus(task.Status)
	m.setActiveTask(task.ID, stage)

	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer m.clearActiveTask(task.ID)
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("task execution panic recovered: task=%s stage=%s panic=%v", task.ID, stage, recovered)
				switch stage {
				case "download":
					_, _ = m.taskService.MarkDownloadFailedWithDetails(context.Background(), task.ID, "system", "scheduler_panic", "scheduler panic while executing download task")
				default:
					_, _ = m.taskService.MarkUploadFailedWithDetails(context.Background(), task.ID, "system", "scheduler_panic", "scheduler panic while executing upload task")
				}
			}
		}()

		var err error
		switch task.Status {
		case model.TaskStatusQueued, model.TaskStatusDownloading, model.TaskStatusDownloadCompleted:
			err = m.downloadExecutor.Execute(ctx, task.ID)
		case model.TaskStatusUploadPending, model.TaskStatusSaving:
			err = m.uploadExecutor.Execute(ctx, task.ID)
		default:
			return
		}

		if err != nil && ctx.Err() == nil {
			log.Printf("task execution failed: task=%s stage=%s err=%v", task.ID, stage, err)
		}
	}()
}

func (m *Manager) setActiveTask(taskID string, stage string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.activeTasks == nil {
		m.activeTasks = make(map[string]string)
	}
	m.activeTasks[taskID] = stage
	if m.startedAt == nil {
		now := time.Now()
		m.startedAt = &now
	}
	if m.eventBus != nil {
		m.eventBus.Publish(eventbus.TaskEvent{TaskID: taskID, Status: stage})
	}
}

func (m *Manager) clearActiveTask(taskID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.activeTasks, taskID)
	if len(m.activeTasks) == 0 {
		m.startedAt = nil
	}
	if m.eventBus != nil {
		m.eventBus.Publish(eventbus.TaskEvent{TaskID: taskID, Status: "done"})
	}
}

func (m *Manager) setRecoverySummary(summary RecoverySummary) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastRecovery = summary
}

func (m *Manager) setRunning(running bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = running
}

func stageFromStatus(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusQueued, model.TaskStatusDownloading, model.TaskStatusDownloadCompleted:
		return "download"
	case model.TaskStatusUploadPending, model.TaskStatusUploading:
		return "uploading"
	case model.TaskStatusSaving:
		return "saving"
	default:
		return ""
	}
}
