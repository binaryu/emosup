package service

import (
	"path/filepath"
	"strings"

	"emosup/backend/internal/model"
)

func isBTTask(task model.Task) bool {
	return strings.EqualFold(task.Source.Type, "bt") || task.Source.BTHash != ""
}

func taskNeedsLocalFile(task model.Task) bool {
	switch task.Status {
	case model.TaskStatusQueued, model.TaskStatusDownloading, model.TaskStatusDownloadCompleted,
		model.TaskStatusUploadPending, model.TaskStatusUploading, model.TaskStatusSaving:
		return true
	default:
		return false
	}
}

func canonicalFilePath(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	value = absPath(toContainerPath(value))
	if resolved, err := filepath.EvalSymlinks(value); err == nil {
		return resolved
	}
	return value
}

// One retention policy is used by upload completion and task deletion. BT
// sources (including legacy unlinked ones) never lose their seed data here.
func (s *TaskService) shouldKeepTaskFile(task model.Task) bool {
	if task.KeepLocalFile || isBTTask(task) {
		return true
	}
	local := canonicalFilePath(task.Download.LocalPath)
	if local == "" {
		return true
	}
	cfg, err := s.store.LoadConfig()
	if err != nil {
		return true
	} // Fail closed when retention cannot be checked.
	root := ResolveLocalMediaRoot(cfg.Local.Root, cfg.Download.Dir, s.store.Root())
	if isDiskSource(task.Source.Type) {
		if task.Status != model.TaskStatusCompleted || !pathInside(canonicalFilePath(root), local) {
			return true
		}
	} else if task.Download.SaveDir == "" || local != filepath.Join(canonicalFilePath(task.Download.SaveDir), buildDownloadFileName(task)) {
		return true
	}
	if isBTProtectedPath(cfg, root, task.Download.LocalPath) {
		return true
	}
	tasks, err := s.store.ListTasks()
	if err != nil {
		return true
	}
	for _, other := range tasks {
		if other.ID != task.ID && (other.KeepLocalFile || isBTTask(other) || taskNeedsLocalFile(other)) && canonicalFilePath(other.Download.LocalPath) == local {
			return true
		}
	}
	return false
}
