package service

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"emosup/backend/internal/client"
	"emosup/backend/internal/model"
)

func TestPauseTaskSchedulingOnly(t *testing.T) {
	for _, tc := range []struct {
		status  model.TaskStatus
		allowed bool
	}{
		{model.TaskStatusQueued, true},
		{model.TaskStatusDownloading, true},
		{model.TaskStatusDownloadCompleted, true},
		{model.TaskStatusUploadPending, true},
		{model.TaskStatusUploading, true},
		{model.TaskStatusSaving, true},
		{model.TaskStatusCompleted, false},
		{model.TaskStatusCanceled, false},
		{model.TaskStatusDownloadFailed, false},
		{model.TaskStatusUploadFailed, false},
		{"unknown", false},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			fileStore := newTaskTestStore(t)
			ts := NewTaskService(fileStore)
			ctx := context.Background()
			const id = "task-pause"
			if err := fileStore.SaveTask(model.Task{
				ID: id, Status: tc.status,
				Download: model.TaskDownload{CompletedBytes: 32, Speed: 16},
				Upload:   model.TaskUpload{UploadedBytes: 8, Speed: 4},
			}); err != nil {
				t.Fatal(err)
			}
			before, err := ts.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			unregister := ts.RegisterTaskRun(id, cancel)
			defer unregister()

			_, pauseErr := ts.PauseTask(ctx, id)
			if tc.allowed {
				if pauseErr != nil {
					t.Fatalf("pause scheduling: %v", pauseErr)
				}
			} else {
				var serviceErr *TaskServiceError
				if !errors.As(pauseErr, &serviceErr) || serviceErr.Code != http.StatusBadRequest {
					t.Fatalf("expected rejected status, got %v", pauseErr)
				}
			}
			if runCtx.Err() != nil {
				t.Fatal("pausing must not cancel the registered run")
			}
			// The run must remain registered so an explicit cancellation still works.
			ts.cancelTaskRun(id)
			if !errors.Is(runCtx.Err(), context.Canceled) {
				t.Fatal("pausing removed the registered run")
			}
			after, err := ts.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if tc.allowed {
				if !after.Paused {
					t.Fatal("task scheduling was not paused")
				}
				before.Paused = true
				before.UpdatedAt = after.UpdatedAt
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("pause changed execution state: before=%+v after=%+v", before, after)
			}
			logs, err := ts.GetTaskLog(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if tc.allowed {
				if len(logs.Items) != 1 || logs.Items[0].Message != "task scheduling paused; current execution will continue" {
					t.Fatalf("unexpected pause logs: %+v", logs.Items)
				}
			} else if len(logs.Items) != 0 {
				t.Fatalf("rejected pause wrote logs: %+v", logs.Items)
			}
		})
	}
}

func TestPauseBlocksSelectedTaskPreparationUntilResume(t *testing.T) {
	for _, stage := range []string{"download", "upload"} {
		t.Run(stage, func(t *testing.T) {
			fileStore := newTaskTestStore(t)
			ts := NewTaskService(fileStore)
			ctx := context.Background()
			id := seedUploadPendingTask(t, ts, fileStore)
			selectTask := ts.GetNextUploadTask
			prepare := func(ctx context.Context, id string) (model.Task, error) {
				return ts.PrepareTaskUpload(ctx, id, 1024)
			}
			wantStatus := model.TaskStatusUploading
			if stage == "download" {
				if _, err := fileStore.UpdateTask(id, func(task *model.Task) error {
					task.Status = model.TaskStatusQueued
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				selectTask = ts.GetNextDownloadTask
				prepare = ts.PrepareTaskDownload
				wantStatus = model.TaskStatusDownloading
			}

			// Reproduce selection before a user pause, then admission afterward.
			selected, found, err := selectTask(ctx, nil)
			if err != nil || !found || selected.ID != id {
				t.Fatalf("select before pause: task=%s found=%v err=%v", selected.ID, found, err)
			}
			if _, err := ts.PauseTask(ctx, id); err != nil {
				t.Fatal(err)
			}
			before, err := ts.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := prepare(ctx, selected.ID); err == nil {
				t.Fatal("selected task started after scheduling was paused")
			} else {
				var serviceErr *TaskServiceError
				if !errors.As(err, &serviceErr) || serviceErr.Code != http.StatusConflict || !strings.Contains(err.Error(), "paused") {
					t.Fatalf("expected paused admission error, got %v", err)
				}
			}
			after, err := ts.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("rejected preparation changed task: before=%+v after=%+v", before, after)
			}
			if _, found, err := selectTask(ctx, nil); err != nil || found {
				t.Fatalf("paused task selected: found=%v err=%v", found, err)
			}

			if _, err := ts.ResumeTask(ctx, id); err != nil {
				t.Fatal(err)
			}
			if _, found, err := selectTask(ctx, nil); err != nil || !found {
				t.Fatalf("resumed task not selected: found=%v err=%v", found, err)
			}
			started, err := prepare(ctx, id)
			if err != nil || started.Paused || started.Status != wantStatus {
				t.Fatalf("prepare after resume: paused=%v status=%s err=%v", started.Paused, started.Status, err)
			}
		})
	}
}

func TestUploadExecutorSkipsPausedTaskUntilResume(t *testing.T) {
	for _, status := range []model.TaskStatus{model.TaskStatusUploadPending, model.TaskStatusSaving} {
		t.Run(string(status), func(t *testing.T) {
			fileStore := newTaskTestStore(t)
			ts := NewTaskService(fileStore)
			ctx := context.Background()
			id := seedUploadPendingTask(t, ts, fileStore)
			if status == model.TaskStatusSaving {
				if _, err := fileStore.UpdateTask(id, func(task *model.Task) error {
					task.Status = status
					task.Upload.Status = "saving"
					task.Upload.FileID = "file-pause"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ts.PauseTask(ctx, id); err != nil {
				t.Fatal(err)
			}
			before, err := ts.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			emos := &stubEmosUploadClient{
				tokenResult: client.EmosUploadTokenResult{
					FileID: "file-pause", UploadURL: "https://upload.example/session",
				},
				uploadProgress: []client.EmosUploadProgress{{UploadedBytes: 1024, TotalBytes: 1024}},
				saveAttempts:   []stubSaveAttempt{{result: client.EmosSaveVideoResult{MediaID: "media-pause"}}},
			}
			executor := NewUploadExecutor(ts, emos, nil, nil)
			cfg, err := fileStore.LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			cfg.Emos.BaseURL = "https://emos.example"
			// The guard must run before both config validation and remote calls.
			for _, token := range []string{"", "demo-token"} {
				cfg.Emos.Token = token
				if err := fileStore.SaveConfig(cfg); err != nil {
					t.Fatal(err)
				}
				if err := executor.Execute(ctx, id); err != nil {
					t.Fatalf("execute paused task: %v", err)
				}
				after, err := ts.GetTask(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(before, after) {
					t.Fatalf("paused executor changed task: before=%+v after=%+v", before, after)
				}
				if emos.tokenCalls != 0 || len(emos.uploadFileCalls) != 0 || len(emos.saveAttempts) != 1 {
					t.Fatal("paused executor called a remote upload/save API")
				}
			}
			if _, err := ts.ResumeTask(ctx, id); err != nil {
				t.Fatal(err)
			}
			if err := executor.Execute(ctx, id); err != nil {
				t.Fatalf("execute resumed task: %v", err)
			}
			after, err := ts.GetTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if after.Paused || after.Status != model.TaskStatusCompleted || after.Upload.MediaID != "media-pause" || len(emos.saveAttempts) != 0 {
				t.Fatalf("resumed task did not finish: %+v", after)
			}
		})
	}
}
