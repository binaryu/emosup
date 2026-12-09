package utils

import (
	"testing"
	"time"
)

func TestSpeedTrackerSteadyRate(t *testing.T) {
	tr := NewSpeedTracker()
	now := time.Now()
	tr.Sample(0, now)
	for i := 1; i <= 10; i++ {
		got := tr.Sample(int64(i)*1024*1024, now.Add(time.Duration(i)*time.Second))
		if got != 1024*1024 {
			t.Fatalf("sample %d: speed = %d, want 1048576", i, got)
		}
	}
}

func TestSpeedTrackerSmoothsBurst(t *testing.T) {
	tr := NewSpeedTracker()
	now := time.Now()
	tr.Sample(0, now)
	tr.Sample(10*1024*1024, now.Add(time.Second)) // burst 10MB/s
	got := tr.Sample(12*1024*1024, now.Add(2*time.Second))
	// EMA after burst: 0.7*10MB/s + 0.3*2MB/s = 7.6MB/s
	burst := float64(10 * 1024 * 1024)
	steady := float64(2 * 1024 * 1024)
	want := int64(0.7*burst + 0.3*steady)
	if got != want {
		t.Fatalf("speed = %d, want %d", got, want)
	}
}

func TestSpeedTrackerStallDecays(t *testing.T) {
	tr := NewSpeedTracker()
	now := time.Now()
	tr.Sample(0, now)
	tr.Sample(10*1024*1024, now.Add(time.Second))
	got := tr.Sample(10*1024*1024, now.Add(2*time.Second)) // no progress → decays toward 0
	if got >= 10*1024*1024 {
		t.Fatalf("expected decay, got %d", got)
	}
}

func TestSpeedTrackerLongGapUsesFullInterval(t *testing.T) {
	tr := NewSpeedTracker()
	now := time.Now()
	tr.Sample(0, now)
	tr.Sample(1024*1024, now.Add(time.Second))
	// A long gap must use its real throughput, not retain the stale 1MiB/s.
	got := tr.Sample(1024*1024+1024, now.Add(31*time.Second))
	if got != 1024/30 {
		t.Fatalf("gap speed = %d, want %d", got, 1024/30)
	}
}

func TestSpeedTrackerLongUploadAcknowledgements(t *testing.T) {
	tr := NewSpeedTracker()
	now := time.Now()
	const resumed = 240 * 1024 * 1024
	const chunk = 60 * 1024 * 1024
	tr.Sample(resumed, now)
	for i := 1; i <= 4; i++ {
		// Idle reporting ticks must not consume the next chunk's time window.
		for second := 1; second < 6; second++ {
			tr.SpeedAt(now.Add(time.Duration((i-1)*6+second) * time.Second))
		}
		got := tr.Sample(resumed+int64(i)*chunk, now.Add(time.Duration(i*6)*time.Second))
		if got != chunk/6 {
			t.Fatalf("chunk %d speed = %d, want %d", i, got, chunk/6)
		}
	}
	lastAck := now.Add(24 * time.Second)
	if got := tr.SpeedAt(lastAck.Add(time.Second)); got <= 0 || got >= chunk/6 {
		t.Fatalf("stale speed must decay: %d", got)
	}
	if got := tr.SpeedAt(lastAck.Add(30 * time.Second)); got != 0 {
		t.Fatalf("stale speed must reach zero: %d", got)
	}
	if got := tr.Sample(resumed+5*chunk, lastAck.Add(30*time.Second)); got != chunk/30 {
		t.Fatalf("idle ticks lost the next acknowledgement interval: %d", got)
	}
}
