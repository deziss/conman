package logfanout

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/pkg/stdcopy"
)

// parseTimestamped splits one Docker log line written with timestamps:
// "<RFC3339Nano> <message>".
func parseTimestamped(raw string) (time.Time, string, bool) {
	i := strings.IndexByte(raw, ' ')
	if i <= 0 {
		return time.Time{}, raw, false
	}
	ts, err := time.Parse(time.RFC3339Nano, raw[:i])
	if err != nil {
		return time.Time{}, raw, false
	}
	return ts, raw[i+1:], true
}

// lineSplitter turns a byte stream into newline-terminated lines.
type lineSplitter struct {
	buf  []byte
	emit func(line string)
}

func (s *lineSplitter) Write(p []byte) (int, error) {
	for _, b := range p {
		if b == '\n' {
			s.flush()
			continue
		}
		s.buf = append(s.buf, b)
	}
	return len(p), nil
}

func (s *lineSplitter) flush() {
	if len(s.buf) == 0 {
		return
	}
	line := strings.TrimSuffix(string(s.buf), "\r")
	s.buf = s.buf[:0]
	s.emit(line)
}

// followLocal streams one container's logs from the backend's own Docker
// client, producing the same line events an agent batch would.
func (h *hub) followLocal(ctx context.Context, m Member) {
	opts := LocalLogOptions{Tail: strconv.Itoa(h.spec.Tail), Follow: true}
	if !h.spec.Since.IsZero() {
		opts.Since = h.spec.Since.UTC().Format(time.RFC3339Nano)
	}
	rc, err := h.m.cfg.Local(ctx, m.ID, opts)
	if err != nil {
		h.post(event{kind: evSource, host: m.HostID, container: m.ID, state: "error", reason: err.Error()})
		return
	}
	defer rc.Close()
	go func() {
		<-ctx.Done()
		_ = rc.Close()
	}()

	emitter := func(stream string) *lineSplitter {
		return &lineSplitter{emit: func(raw string) {
			ts, msg, ok := parseTimestamped(raw)
			if !ok {
				ts, msg = h.m.cfg.Now(), raw
			}
			l := Line{C: m.ID, T: ts.UTC().Format(time.RFC3339Nano), S: stream, M: msg, ts: ts}
			h.post(event{kind: evLines, host: m.HostID, lines: []Line{l}, local: true})
		}}
	}
	outW, errW := emitter("stdout"), emitter("stderr")
	_, copyErr := stdcopy.StdCopy(outW, errW, rc)
	outW.flush()
	errW.flush()
	if ctx.Err() != nil {
		return
	}
	reason := "log stream ended"
	if copyErr != nil && !errors.Is(copyErr, io.EOF) {
		reason = copyErr.Error()
	}
	h.post(event{kind: evSource, host: m.HostID, container: m.ID, state: "closed", reason: reason})
}
