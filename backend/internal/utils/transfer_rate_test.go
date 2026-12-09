package utils

import (
	"testing"
	"time"
)

func TestBufferedReadsShareSpeedWindow(t *testing.T) {
	s := NewSpeedTracker()
	now := time.Now()
	s.Sample(0, now)
	if got := s.Sample(900, now.Add(time.Microsecond)); got != 0 {
		t.Fatalf("buffered read spike: %d", got)
	}
	if got := s.Sample(1000, now.Add(time.Second)); got != 1000 {
		t.Fatalf("lost buffered bytes: %d", got)
	}
}
func TestIdleWindowHasNoTraffic(t *testing.T) {
	m := NewThroughputMeter()
	now := time.Now()
	m.Sample(now)
	m.Add(100)
	m.Sample(now.Add(time.Second))
	if got := m.Sample(now.Add(2 * time.Second)); got != 0 {
		t.Fatalf("idle throughput = %v", got)
	}
}
