package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"emosup/backend/internal/model"
)

func TestCacheProtectsMappedSeedsLegacySeedsAndPendingUploads(t *testing.T) {
	t.Parallel()
	f := newBTFixture(t)
	cfg, err := f.store.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Download.Dir = f.root
	if err := f.store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(f.root, "seeds", "Show", "S01E01.mkv")
	orphan := filepath.Join(f.root, "orphan.mkv")
	legacy := filepath.Join(f.root, "legacy-seed.mkv")
	pending := filepath.Join(f.root, "pending.mkv")
	part := filepath.Join(f.root, "downloading.mkv.partmulti")
	for _, path := range []string{orphan, legacy, pending, part} {
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []model.Task{
		{ID: "legacy", Status: model.TaskStatusCompleted, Source: model.TaskSource{Type: "bt"}, Download: model.TaskDownload{LocalPath: legacy}},
		{ID: "pending", Status: model.TaskStatusUploadPending, Source: model.TaskSource{Type: "local"}, Download: model.TaskDownload{LocalPath: pending}},
		{ID: "downloading", Status: model.TaskStatusDownloading, Download: model.TaskDownload{LocalPath: filepath.Join(f.root, "downloading.mkv")}},
	} {
		task.CreatedAt = time.Now()
		task.UpdatedAt = time.Now()
		if err := f.store.SaveTask(task); err != nil {
			t.Fatal(err)
		}
	}
	cache := NewCacheService(f.store)
	list, err := cache.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range list.Entries {
		if entry.Path == seed || entry.Path == legacy {
			t.Fatal("seed data appeared as cache")
		}
	}
	deleted, failed, err := cache.Delete(context.Background(), []string{orphan, seed, legacy, pending, part})
	if err != nil || len(deleted) != 1 || deleted[0] != orphan || len(failed) != 4 {
		t.Fatalf("unsafe cache cleanup: deleted=%v failed=%v err=%v", deleted, failed, err)
	}
	for _, path := range []string{seed, legacy, pending, part} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("protected file missing: %s %v", path, err)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.mkv")
	if err := os.WriteFile(outside, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.root, "escape")
	if err := os.Symlink(filepath.Dir(outside), link); err != nil {
		t.Fatal(err)
	}
	deleted, failed, err = cache.Delete(context.Background(), []string{filepath.Join(link, "outside.mkv"), f.root})
	if err != nil || len(deleted) != 0 || len(failed) != 2 {
		t.Fatalf("unsafe paths accepted: %v %v %v", deleted, failed, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("cache traversal deleted outside data")
	}
}

func TestAutomaticCleanupProtectsSeedAliasesAndSharedFiles(t *testing.T) {
	t.Parallel()
	f := newBTFixture(t)
	seed := filepath.Join(f.root, "seeds", "Show", "S01E01.mkv")
	// A local-source task must not bypass protection for a configured seed directory.
	f.tasks.removeTaskDownloadedFiles(model.Task{ID: "local-alias", Source: model.TaskSource{Type: "local"}, Download: model.TaskDownload{LocalPath: seed}})
	if _, err := os.Stat(seed); err != nil {
		t.Fatal("local-source task removed seed data")
	}
	shared := filepath.Join(f.root, "shared.mkv")
	if err := os.WriteFile(shared, []byte("shared"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, task := range []model.Task{
		{ID: "first", Status: model.TaskStatusCompleted, Download: model.TaskDownload{LocalPath: shared}},
		{ID: "second", Status: model.TaskStatusUploadPending, Download: model.TaskDownload{LocalPath: shared}},
	} {
		task.CreatedAt = time.Now()
		task.UpdatedAt = time.Now()
		if err := f.store.SaveTask(task); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.tasks.DeleteTask(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatal("deleting one task broke another pending upload")
	}
}
