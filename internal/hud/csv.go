package hud

import (
	"bufio"
	"fmt"
	"os"
)

// CSVLogger writes one row per frame to --perf-log out.csv, so the Go
// and Rust builds can be compared directly on the same numbers the
// overlay shows.
type CSVLogger struct {
	f *os.File
	w *bufio.Writer
}

func NewCSVLogger(path string) (*CSVLogger, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "fps,refresh_hz,p50_ms,p99_ms,dropped_frames,parse_ms,render_ms,mem_alloc_mb,gc_pause_p99_ms")
	return &CSVLogger{f: f, w: w}, nil
}

func (c *CSVLogger) WriteRow(st Stats) error {
	_, err := fmt.Fprintf(c.w, "%.2f,%.2f,%.3f,%.3f,%d,%.3f,%.3f,%.2f,%.3f\n",
		st.FPS, st.RefreshHz,
		float64(st.P50.Microseconds())/1000,
		float64(st.P99.Microseconds())/1000,
		st.DroppedFrames,
		float64(st.ParseTime.Microseconds())/1000,
		float64(st.RenderTime.Microseconds())/1000,
		st.MemAllocMB,
		float64(st.GCPauseP99.Microseconds())/1000,
	)
	return err
}

func (c *CSVLogger) Close() error {
	c.w.Flush()
	return c.f.Close()
}
