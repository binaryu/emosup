package eventbus

import (
	"encoding/json"
	"sync"
)

type TaskEvent struct {
	TaskID     string  `json:"task_id"`
	Status     string  `json:"status"`
	UpdatedAt  string  `json:"updated_at,omitempty"`
	RetryCount int     `json:"retry_count"`
	DlProg     float64 `json:"dl_prog,omitempty"`
	DlSpeed    int64   `json:"dl_speed,omitempty"`
	DlDone     int64   `json:"dl_done,omitempty"`
	DlTotal    int64   `json:"dl_total,omitempty"`
	UlProg     float64 `json:"ul_prog,omitempty"`
	UlSpeed    int64   `json:"ul_speed,omitempty"`
	UlDone     int64   `json:"ul_done,omitempty"`
	UlTotal    int64   `json:"ul_total,omitempty"`
}

// Transfer progress is a snapshot, not an optional-field patch. Zero must
// clear a previous speed/progress/total. Bare phase notifications remain
// sparse, so starting an upload does not erase its resume checkpoint.
func (e TaskEvent) MarshalJSON() ([]byte, error) {
	type event TaskEvent
	if e.Status == "downloading" {
		return json.Marshal(struct {
			event
			DlProg  float64 `json:"dl_prog"`
			DlSpeed int64   `json:"dl_speed"`
			DlDone  int64   `json:"dl_done"`
			DlTotal int64   `json:"dl_total"`
		}{event(e), e.DlProg, e.DlSpeed, e.DlDone, e.DlTotal})
	}
	if e.Status == "uploading" && e.UlTotal > 0 {
		return json.Marshal(struct {
			event
			UlProg  float64 `json:"ul_prog"`
			UlSpeed int64   `json:"ul_speed"`
			UlDone  int64   `json:"ul_done"`
			UlTotal int64   `json:"ul_total"`
		}{event(e), e.UlProg, e.UlSpeed, e.UlDone, e.UlTotal})
	}
	return json.Marshal(event(e))
}

type Bus struct {
	mu          sync.RWMutex
	subscribers map[chan TaskEvent]struct{}
}

func New() *Bus {
	return &Bus{
		subscribers: make(map[chan TaskEvent]struct{}),
	}
}

func (b *Bus) Subscribe() chan TaskEvent {
	// Larger buffer absorbs short UI freezes without dropping progress ticks.
	ch := make(chan TaskEvent, 256)
	b.mu.Lock()
	b.subscribers[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

func (b *Bus) Unsubscribe(ch chan TaskEvent) {
	b.mu.Lock()
	delete(b.subscribers, ch)
	close(ch)
	b.mu.Unlock()
}

func (b *Bus) Publish(event TaskEvent) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subscribers {
		select {
		case ch <- event:
		default:
			// Channel full: drop one stale event then push latest so UI keeps freshest progress.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- event:
			default:
			}
		}
	}
}
