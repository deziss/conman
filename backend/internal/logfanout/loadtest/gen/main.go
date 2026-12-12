// Command gen is the load generator that runs inside each benchmark container.
// It prints timestamped, sequence-numbered lines at a fixed rate until the
// duration elapses, then prints one "done" line with what it actually emitted,
// so the harness can compare produced against delivered.
//
// Every line is "<RFC3339Nano emit time> seq=<n> gen=<id> <padding>". The
// timestamp is taken when the line is written, so end-to-end latency is
// measured from it. The generator and the harness run on the same host, so
// they share a clock.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

func main() {
	id := flag.String("id", "gen", "generator id, printed in every line")
	rate := flag.Int("rate", 200, "lines per second")
	dur := flag.Duration("dur", 60*time.Second, "how long to emit")
	startNS := flag.Int64("start", 0, "unix nanoseconds to wait for before emitting (0 = now)")
	flag.Parse()

	if *startNS > 0 {
		if d := time.Until(time.Unix(0, *startNS)); d > 0 {
			time.Sleep(d)
		}
	}

	w := bufio.NewWriterSize(os.Stdout, 64<<10)
	pad := strings.Repeat("x", 80)
	t0 := time.Now()
	var seq int64
	for {
		el := time.Since(t0)
		if el >= *dur {
			break
		}
		// Catch up to the schedule rather than sleeping per line: the 5 ms tick
		// keeps wakeups low, and the target keeps the average rate exact.
		target := int64(el.Seconds() * float64(*rate))
		for seq < target {
			seq++
			fmt.Fprintf(w, "%s seq=%d gen=%s %s\n", time.Now().UTC().Format(time.RFC3339Nano), seq, *id, pad)
		}
		w.Flush()
		time.Sleep(5 * time.Millisecond)
	}
	elapsed := time.Since(t0).Seconds()
	achieved := float64(seq) / elapsed
	fmt.Fprintf(w, "%s done gen=%s emitted=%d elapsed=%.3f achieved=%.1f\n",
		time.Now().UTC().Format(time.RFC3339Nano), *id, seq, elapsed, achieved)
	w.Flush()
}
