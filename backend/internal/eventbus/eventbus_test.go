package eventbus

import (
	"encoding/json"
	"testing"
)

func TestProgressSnapshotIncludesAttemptAndServerTime(t *testing.T) {
	for _, status := range []string{"downloading", "uploading"} {
		event := TaskEvent{TaskID: "task", Status: status, UpdatedAt: "2026-01-01T00:00:00.123456789Z", RetryCount: 2, DlTotal: 1024, UlTotal: 1024}
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var decoded TaskEvent
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.UpdatedAt != event.UpdatedAt || decoded.RetryCount != 2 {
			t.Fatalf("missing progress revision: %s", data)
		}
	}
}

func TestUploadSnapshotPreservesZeroValues(t *testing.T) {
	for _, event := range []TaskEvent{
		{TaskID: "task", Status: "uploading", UlTotal: 1024},
		{TaskID: "task", Status: "uploading", UlTotal: 1024, UlDone: 512, UlProg: 50},
		{TaskID: "task", Status: "uploading"}, // Bare phase signal, no checkpoint.
		{TaskID: "task", Status: "done"},
	} {
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]float64{
			"ul_prog": event.UlProg, "ul_speed": float64(event.UlSpeed),
			"ul_done": float64(event.UlDone), "ul_total": float64(event.UlTotal),
		} {
			value, exists := fields[key]
			if exists != (event.UlTotal > 0) {
				t.Fatalf("key=%s exists=%t: %s", key, exists, data)
			}
			if exists {
				var got float64
				if err := json.Unmarshal(value, &got); err != nil || got != want {
					t.Fatalf("key=%s value=%s want=%v", key, value, want)
				}
			}
		}
	}
}

func TestDownloadSnapshotPreservesZeroValues(t *testing.T) {
	for _, event := range []TaskEvent{
		{TaskID: "task", Status: "downloading", DlDone: 512},
		{TaskID: "task", Status: "downloading", DlDone: 512, DlTotal: 1024, DlProg: 50},
		{TaskID: "task", Status: "download"},
		{TaskID: "task", Status: "uploading", UlTotal: 1024},
		{TaskID: "task", Status: "done"},
	} {
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]float64{
			"dl_prog": event.DlProg, "dl_speed": float64(event.DlSpeed),
			"dl_done": float64(event.DlDone), "dl_total": float64(event.DlTotal),
		} {
			value, exists := fields[key]
			if exists != (event.Status == "downloading") {
				t.Fatalf("status=%s key=%s exists=%t: %s", event.Status, key, exists, data)
			}
			if exists {
				var got float64
				if err := json.Unmarshal(value, &got); err != nil || got != want {
					t.Fatalf("key=%s value=%s want=%v", key, value, want)
				}
			}
		}
	}
}
