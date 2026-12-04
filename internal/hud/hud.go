// Package hud implements Glide's performance HUD: a small ring of
// recent frame timings turned into FPS/p50/p99/dropped-frame stats, an
// on-screen overlay, and a --perf-log CSV writer with the same numbers.
package hud

import (
	"runtime/metrics"
	"slices"
	"sync"
	"time"
)

type sample struct {
	at         time.Time
	frameTime  time.Duration
	parseTime  time.Duration
	renderTime time.Duration
}

// Monitor accumulates frame timings over a rolling 2s window and derives
// FPS/percentile/dropped-frame stats from them.
type Monitor struct {
	mu      sync.Mutex
	samples []sample
	window  time.Duration

	dropped         int
	droppedSince    time.Time
	refreshInterval time.Duration // current expected frame interval
}

func NewMonitor() *Monitor {
	return &Monitor{
		window:          2 * time.Second,
		droppedSince:    time.Now(),
		refreshInterval: time.Second / 120,
	}
}

// SetRefreshInterval updates the expected per-frame interval (derived
// from the display's current refresh rate), used to decide what counts
// as a dropped frame (>1.5x this interval, per spec).
func (m *Monitor) SetRefreshInterval(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d > 0 {
		m.refreshInterval = d
	}
}

// RecordFrame logs one frame's timings. frameTime is the wall-clock gap
// since the previous frame; parseTime/renderTime are this frame's
// breakdown, shown directly in the overlay.
func (m *Monitor) RecordFrame(frameTime, parseTime, renderTime time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	m.samples = append(m.samples, sample{now, frameTime, parseTime, renderTime})
	cutoff := now.Add(-m.window)
	i := 0
	for i < len(m.samples) && m.samples[i].at.Before(cutoff) {
		i++
	}
	m.samples = m.samples[i:]

	if frameTime > m.refreshInterval*3/2 {
		m.dropped++
	}
}

// ResetDropped zeroes the dropped-frame counter; called when the HUD is
// opened, since the spec counts drops "since the HUD opened".
func (m *Monitor) ResetDropped() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropped = 0
	m.droppedSince = time.Now()
}

type Stats struct {
	FPS           float64
	RefreshHz     float64
	P50           time.Duration
	P99           time.Duration
	DroppedFrames int
	ParseTime     time.Duration
	RenderTime    time.Duration
	MemAllocMB    float64
	GCPauseP99    time.Duration
}

// Snapshot computes current stats. actualFPS/refreshHz are passed in
// since they come from the GUI toolkit (ebiten.ActualFPS and the
// display link), which this package doesn't depend on.
func (m *Monitor) Snapshot(actualFPS, refreshHz float64) Stats {
	m.mu.Lock()
	defer m.mu.Unlock()

	st := Stats{FPS: actualFPS, RefreshHz: refreshHz, DroppedFrames: m.dropped}
	if len(m.samples) == 0 {
		return st
	}
	last := m.samples[len(m.samples)-1]
	st.ParseTime = last.parseTime
	st.RenderTime = last.renderTime

	durs := make([]time.Duration, len(m.samples))
	for i, s := range m.samples {
		durs[i] = s.frameTime
	}
	slices.Sort(durs)
	st.P50 = percentile(durs, 0.50)
	st.P99 = percentile(durs, 0.99)

	st.MemAllocMB, st.GCPauseP99 = goMemStats()
	return st
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(p * float64(len(sorted)-1))
	return sorted[idx]
}

// goMemStats reads heap usage and GC pause p99 straight from
// runtime/metrics, per the spec's "GC pause p99 (Go only)" HUD line.
func goMemStats() (allocMB float64, gcPauseP99 time.Duration) {
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/pauses:seconds"},
	}
	metrics.Read(samples)

	if samples[0].Value.Kind() == metrics.KindUint64 {
		allocMB = float64(samples[0].Value.Uint64()) / (1024 * 1024)
	}
	if samples[1].Value.Kind() == metrics.KindFloat64Histogram {
		h := samples[1].Value.Float64Histogram()
		gcPauseP99 = time.Duration(histogramPercentile(h, 0.99) * float64(time.Second))
	}
	return
}

func histogramPercentile(h *metrics.Float64Histogram, p float64) float64 {
	if h == nil || len(h.Counts) == 0 {
		return 0
	}
	var total uint64
	for _, c := range h.Counts {
		total += c
	}
	if total == 0 {
		return 0
	}
	target := uint64(p * float64(total))
	var cum uint64
	for i, c := range h.Counts {
		cum += c
		if cum >= target {
			// Bucket i spans [Buckets[i], Buckets[i+1]); report its midpoint.
			if i+1 < len(h.Buckets) {
				return (h.Buckets[i] + h.Buckets[i+1]) / 2
			}
			return h.Buckets[i]
		}
	}
	return 0
}
