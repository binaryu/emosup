package utils

import (
	"math"
	"sync"
	"time"
)

// SpeedTracker computes a smoothed instantaneous transfer rate from cumulative
// byte samples. It uses exponential moving average so short bursts or stalls
// don't dominate the displayed speed.
type SpeedTracker struct {
	mu        sync.Mutex
	lastTime  time.Time
	lastBytes int64
	ema       int64
	lastSpeed int64
}

func NewSpeedTracker() *SpeedTracker {
	return &SpeedTracker{}
}

// Sample records cumulative bytes over the full elapsed interval. A long
// interval replaces stale smoothing, but never discards acknowledged bytes.
const gapReset = 5 * time.Second

func (t *SpeedTracker) Sample(bytes int64, now time.Time) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.lastTime.IsZero() {
		t.lastTime = now
		t.lastBytes = bytes
		t.lastSpeed = 0
		return 0
	}

	dt := now.Sub(t.lastTime)
	// Coalesce adjacent read/segment completion callbacks. Sampling them
	// separately turns buffered bytes into fictitious instantaneous bursts.
	if dt < 250*time.Millisecond {
		return t.lastSpeed
	}

	delta := bytes - t.lastBytes
	if delta < 0 {
		delta = 0
	}

	instant := int64(float64(delta) / dt.Seconds())
	if t.ema == 0 || dt > gapReset {
		t.ema = instant
	} else {
		// alpha 0.3 → ~4s effective window at 1s samples.
		t.ema = int64(0.7*float64(t.ema) + 0.3*float64(instant))
	}
	if t.ema < 0 {
		t.ema = 0
	}

	t.lastSpeed = t.ema
	t.lastTime = now
	t.lastBytes = bytes
	return t.ema
}

// SpeedAt decays a stale estimate without advancing the byte/time baseline.
// Upload acknowledgements arrive in chunks: idle ticks must not shorten the
// interval used when the next acknowledgement finally arrives.
func (t *SpeedTracker) SpeedAt(now time.Time) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	idle := now.Sub(t.lastTime)
	if t.lastTime.IsZero() || idle >= 30*time.Second {
		return 0
	}
	if idle <= 0 {
		return t.lastSpeed
	}
	return int64(float64(t.lastSpeed) * math.Pow(0.7, idle.Seconds()))
}

// Speed returns the last computed speed without recording a sample.
func (t *SpeedTracker) Speed() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastSpeed
}

// Reset clears the tracker state (e.g. when a transfer restarts).
func (t *SpeedTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastTime = time.Time{}
	t.lastBytes = 0
	t.ema = 0
	t.lastSpeed = 0
}
