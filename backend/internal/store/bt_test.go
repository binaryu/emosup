package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"emosup/backend/internal/model"
)

func seedBTStoreScan(t *testing.T, s *FileStore, id string) model.Task {
	t.Helper()
	zero := 0
	now := time.Now()
	hash := strings.Repeat("a", 40)
	scan := model.ScanSession{ID: id, Source: "bt", BTHash: hash, Status: model.ScanSessionStatusCompleted,
		TotalCount: 1, MatchedCount: 1, CreatedAt: now, UpdatedAt: now,
		Items: []model.ScanItem{{ID: id + "-item", ScanSessionID: id, BTFileIndex: &zero, FileName: "S01E01.mkv", Confirmed: true, SelectedItemType: "ve", SelectedItemID: 101, MatchStatus: model.MatchStatusMatched}},
	}
	if err := s.SaveScan(scan); err != nil {
		t.Fatal(err)
	}
	return model.Task{ID: id + "-task", ScanSessionID: id, ScanItemID: id + "-item", Status: model.TaskStatusUploadPending,
		Source: model.TaskSource{Type: "bt", BTHash: hash, BTFileIndex: &zero, FileName: "S01E01.mkv"},
		Target: model.TaskTarget{ItemType: "ve", ItemID: 101}, CreatedAt: now, UpdatedAt: now,
	}
}

func TestBTMetadataSurvivesAllWritesAndReopen(t *testing.T) {
	root := t.TempDir()
	s := NewFileStore(root)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	task := seedBTStoreScan(t, s, "scan")
	if err := s.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTask(task.ID, func(task *model.Task) error { task.Upload.Progress = 42; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateScanItem("scan", "scan-item", func(item *model.ScanItem) error { item.SelectedTitle = "edited"; return nil }); err != nil {
		t.Fatal(err)
	}
	manual := task
	manual.ID = "manual"
	manual.Source.BTFileIndex = nil
	if _, err := s.CreateManualTasks(context.Background(), []model.Task{manual}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTask(model.Task{ID: "non-bt", Status: model.TaskStatusQueued}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScan(model.ScanSession{ID: "non-bt-scan", Status: model.ScanSessionStatusCompleted, TotalCount: 1, Items: []model.ScanItem{{ID: "non-bt-item", ScanSessionID: "non-bt-scan"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = NewFileStore(root)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetTask(task.ID)
	if err != nil || got.Source.BTHash != task.Source.BTHash || got.Source.BTFileIndex == nil || *got.Source.BTFileIndex != 0 || got.Upload.Progress != 42 {
		t.Fatalf("task metadata lost: %+v, %v", got, err)
	}
	got, err = s.GetTask("manual")
	if err != nil || got.Source.BTHash != task.Source.BTHash || got.Source.BTFileIndex != nil {
		t.Fatalf("nil index became zero: %+v, %v", got.Source, err)
	}
	scan, err := s.GetScan("scan")
	if err != nil || scan.BTHash != task.Source.BTHash || scan.Items[0].BTFileIndex == nil || *scan.Items[0].BTFileIndex != 0 || scan.Items[0].SelectedTitle != "edited" {
		t.Fatalf("scan metadata lost: %+v, %v", scan, err)
	}
	if tasks, err := s.ListBTTasks(); err != nil || len(tasks) != 2 {
		t.Fatalf("BT task filter: %+v %v", tasks, err)
	}
	s.DB().SetMaxOpenConns(1) // list cannot borrow another connection while holding parent rows
	if scans, err := s.ListBTScans(); err != nil || len(scans) != 1 || scans[0].BTHash != task.Source.BTHash {
		t.Fatalf("scan list metadata: %+v, %v", scans, err)
	}
}

func TestBTColumnsMigrateWithoutLosingLegacyRows(t *testing.T) {
	root := t.TempDir()
	s := NewFileStore(root)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	task := seedBTStoreScan(t, s, "legacy")
	task.KeepLocalFile = true
	if err := s.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	// Build the pre-BT schema while retaining its existing task/scan rows.
	for _, ddl := range []string{
		"DROP INDEX idx_tasks_bt_source_target",
		"ALTER TABLE tasks DROP COLUMN source_bt_hash", "ALTER TABLE tasks DROP COLUMN source_bt_file_index",
		"ALTER TABLE scans DROP COLUMN bt_hash", "ALTER TABLE scan_items DROP COLUMN bt_file_index",
	} {
		if _, err := s.DB().Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = NewFileStore(root)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetTask(task.ID)
	if err != nil || got.Source.BTHash != "" || got.Source.BTFileIndex != nil || !got.KeepLocalFile || got.Source.FileName != task.Source.FileName {
		t.Fatalf("legacy task changed: %+v, %v", got, err)
	}
	scan, err := s.GetScan("legacy")
	if err != nil || scan.BTHash != "" || scan.Items[0].BTFileIndex != nil {
		t.Fatalf("legacy scan changed: %+v, %v", scan, err)
	}
}

func TestBTBatchDeduplicatesAcrossScansAtomically(t *testing.T) {
	s := NewFileStore(t.TempDir())
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var input []model.Task
	for i := 0; i < 2; i++ {
		input = append(input, seedBTStoreScan(t, s, fmt.Sprintf("scan-%d", i)))
	}
	results := make(chan TaskBatchCreateResult, 2)
	errors := make(chan error, 2)
	var wg sync.WaitGroup
	for _, task := range input {
		wg.Add(1)
		go func(task model.Task) {
			defer wg.Done()
			result, err := s.CreateTasksForScan(context.Background(), task.ScanSessionID, []model.Task{task})
			results <- result
			errors <- err
		}(task)
	}
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	created, failed, id := 0, 0, ""
	for result := range results {
		created += len(result.Created)
		failed += len(result.Failed)
		if len(result.Created) > 0 {
			id = result.Created[0].ID
		}
	}
	if created != 1 || failed != 1 {
		t.Fatalf("created=%d failed=%d", created, failed)
	}
	if _, err := s.UpdateTask(id, func(task *model.Task) error { task.Status = model.TaskStatusCompleted; return nil }); err != nil {
		t.Fatal(err)
	}
	third := seedBTStoreScan(t, s, "third")
	result, err := s.CreateTasksForScan(context.Background(), third.ScanSessionID, []model.Task{third})
	if err != nil || len(result.Created) != 0 || len(result.Failed) != 1 {
		t.Fatalf("completed task duplicated: %+v, %v", result, err)
	}
	third.Target.ItemID = 102
	stale, err := s.CreateTasksForScan(context.Background(), third.ScanSessionID, []model.Task{third})
	if err != nil || len(stale.Failed) != 1 || len(stale.Created) != 0 {
		t.Fatalf("stale selection queued: %+v %v", stale, err)
	}
	if _, err := s.UpdateScanItem(third.ScanSessionID, third.ScanItemID, func(i *model.ScanItem) error { i.SelectedItemID = 102; return nil }); err != nil {
		t.Fatal(err)
	}
	result, err = s.CreateTasksForScan(context.Background(), third.ScanSessionID, []model.Task{third})
	if err != nil || len(result.Created) != 1 {
		t.Fatalf("different target blocked: %+v, %v", result, err)
	}
	if _, err := s.UpdateTask(id, func(task *model.Task) error { task.Status = model.TaskStatusCanceled; return nil }); err != nil {
		t.Fatal(err)
	}
	fourth := seedBTStoreScan(t, s, "fourth")
	result, err = s.CreateTasksForScan(context.Background(), fourth.ScanSessionID, []model.Task{fourth})
	if err != nil || len(result.Created) != 1 {
		t.Fatalf("canceled task blocked replacement: %+v, %v", result, err)
	}
}
