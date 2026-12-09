package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"emosup/backend/internal/model"
	"emosup/backend/internal/service"
	"emosup/backend/internal/store"
)

func TestRecoverMixedTasksLeavesAllWorkToNormalScheduler(t *testing.T) {
	for _, savingName := range []string{"a-saving", "z-saving"} {
		t.Run(savingName, func(t *testing.T) {
			fs := store.NewFileStore(t.TempDir())
			if err := fs.Init(); err != nil {
				t.Fatal(err)
			}
			ts := service.NewTaskService(fs)
			de := service.NewDownloadExecutor(ts, nil, nil, nil)
			manager := NewManager(ts, de, nil, time.Second, 1, nil, nil)
			dir := t.TempDir()
			now := time.Now()
			for _, seed := range []struct {
				id     string
				status model.TaskStatus
			}{
				{savingName, model.TaskStatusSaving},
				{"b-download", model.TaskStatusDownloading},
				{"c-download", model.TaskStatusDownloading},
				{"d-upload", model.TaskStatusUploadPending},
			} {
				path := filepath.Join(dir, seed.id)
				if err := os.WriteFile(path, make([]byte, 1024), 0600); err != nil {
					t.Fatal(err)
				}
				downloadStatus := "complete"
				if seed.status == model.TaskStatusDownloading {
					downloadStatus = "active"
				}
				if err := fs.SaveTask(model.Task{
					ID: seed.id, Status: seed.status, Paused: true,
					Source:    model.TaskSource{Type: "openlist", FileName: seed.id, FileSize: 512},
					Download:  model.TaskDownload{Status: downloadStatus, LocalPath: path, TotalBytes: 1024, CompletedBytes: 1024},
					Upload:    model.TaskUpload{FileID: "uploaded-file"},
					Target:    model.TaskTarget{ItemType: "ve", ItemID: 1},
					CreatedAt: now, UpdatedAt: now,
				}); err != nil {
					t.Fatal(err)
				}
			}
			summary, err := manager.recover(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if summary.DownloadingRecovered != 2 || summary.DownloadingFailed != 0 || summary.SavingResumed != 1 || summary.UploadPending != 1 {
				t.Fatalf("incorrect recovery summary: %+v", summary)
			}
			if len(manager.RuntimeStatus().CurrentTaskIDs) != 0 {
				t.Fatal("recovery must not bypass normal scheduling/pause checks")
			}
			for id, expected := range map[string]model.TaskStatus{
				savingName: model.TaskStatusSaving, "b-download": model.TaskStatusQueued,
				"c-download": model.TaskStatusQueued, "d-upload": model.TaskStatusUploadPending,
			} {
				task, err := ts.GetTask(context.Background(), id)
				if err != nil {
					t.Fatal(err)
				}
				if task.Status != expected || !task.Paused {
					t.Fatalf("task %s: status=%s paused=%t", id, task.Status, task.Paused)
				}
				if _, err := os.Stat(filepath.Join(dir, id)); err != nil {
					t.Fatalf("recovery lost local file %s: %v", id, err)
				}
			}
		})
	}
}
