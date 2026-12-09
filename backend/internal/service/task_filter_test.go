package service

import (
	"context"
	"testing"

	"emosup/backend/internal/model"
)

func TestTaskBatchFilterMatchesListAndSelectAll(t *testing.T) {
	fs := newTaskTestStore(t)
	s := NewTaskService(fs)
	for _, task := range []model.Task{
		{ID: "one", ScanSessionID: "batch-a", Status: model.TaskStatusQueued},
		{ID: "two", ScanSessionID: "batch-a", Status: model.TaskStatusCompleted},
		{ID: "three", ScanSessionID: "batch-b", Status: model.TaskStatusQueued},
	} {
		if err := fs.SaveTask(task); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		filter ListTasksRequest
		count  int
	}{
		{ListTasksRequest{ScanID: "batch-a"}, 2},
		{ListTasksRequest{ScanID: "batch-a", Status: "queued"}, 1},
		{ListTasksRequest{IDs: "one,three"}, 2},
		{ListTasksRequest{IDs: "three", ScanID: "batch-a"}, 0},
		{ListTasksRequest{IDs: "missing"}, 0},
	} {
		list, err := s.ListTasks(context.Background(), test.filter)
		if err != nil || list.Total != test.count {
			t.Fatalf("list: %+v %v", list, err)
		}
		ids, err := s.ListAllTaskIDs(context.Background(), test.filter)
		if err != nil || len(ids) != test.count {
			t.Fatalf("select all escaped filter: %v %v", ids, err)
		}
	}
	for _, bad := range []string{"one,,two", " , "} {
		if _, err := s.ListTasks(context.Background(), ListTasksRequest{IDs: bad}); err == nil {
			t.Fatal("invalid filter broadened the queue")
		}
		if _, err := s.ListAllTaskIDs(context.Background(), ListTasksRequest{IDs: bad}); err == nil {
			t.Fatal("invalid filter broadened select-all")
		}
	}
	if list, err := s.ListTasks(context.Background(), ListTasksRequest{Page: int(^uint(0) >> 1)}); err != nil || len(list.Items) != 0 {
		t.Fatalf("large page: %+v %v", list, err)
	}
}
