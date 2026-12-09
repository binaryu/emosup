package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"emosup/backend/internal/model"
)

func TestFailedMigrationRollsBackSchema(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "emosup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// An incompatible tasks table prevents creation of the status index.
	if _, err := db.Exec("CREATE TABLE tasks(id TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	s := NewFileStore(root)
	if err := s.Init(); err == nil {
		t.Fatal("expected migration failure")
	}
	if s.DB() != nil {
		t.Fatal("failed Init retained database handle")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name IN ('config','scans','scan_items')").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("migration left %d partial tables", count)
	}
}

func TestStartupCleansOnlyEmptyScans(t *testing.T) {
	root := t.TempDir()
	s := NewFileStore(root)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, scan := range []model.ScanSession{
		{ID: "empty", TotalCount: 1},
		{ID: "keep", Status: "failed", Items: []model.ScanItem{{ID: "item", ScanSessionID: "keep"}}},
	} {
		if err := s.SaveScan(scan); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := NewFileStore(root)
	if err := reopened.Init(); err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetScan("keep")
	if err != nil || len(got.Items) != 1 {
		t.Fatalf("lost scan details: %v, %v", got, err)
	}
	var count int
	if err := reopened.db.QueryRow("SELECT COUNT(*) FROM scans WHERE id='empty'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("empty scan survived startup cleanup")
	}
}
