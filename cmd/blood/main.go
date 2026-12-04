// Command blood is Bloo's background server: it owns the PTYs and
// shells, keeps sessions alive when the window closes, and streams raw
// PTY bytes. It does no terminal emulation.
package main

import (
	"flag"
	"log"

	"bloo/internal/server"
)

func main() {
	socketFlag := flag.String("socket", "", "unix socket path (default: $TMPDIR/bloo-$UID/blood.sock)")
	ringFlag := flag.Int("ring-size", 0, "per-pane output ring buffer size in bytes (default: 4MB)")
	flag.Parse()

	socketPath := *socketFlag
	if socketPath == "" {
		socketPath = server.DefaultSocketPath()
	}

	srv := server.New(socketPath, *ringFlag)
	log.Printf("blood: listening on %s", socketPath)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("blood: %v", err)
	}
}
