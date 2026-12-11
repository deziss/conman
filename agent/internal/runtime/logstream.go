package runtime

import (
	"bufio"
	"encoding/binary"
	"io"
	"strings"
	"time"
)

// dockerLogStream demultiplexes a Docker log response into lines. Docker frames
// non-TTY output as [stream, 0, 0, 0, size(be32)] + payload; TTY output is raw
// text. Both are handled, so the stream works for either container mode.
type dockerLogStream struct {
	rc         io.ReadCloser
	br         *bufio.Reader
	mux        bool
	timestamps bool
	queue      []LogLine
	partial    map[byte][]byte
	done       bool
}

func newDockerLogStream(rc io.ReadCloser, timestamps bool) *dockerLogStream {
	br := bufio.NewReaderSize(rc, 32*1024)
	s := &dockerLogStream{rc: rc, br: br, timestamps: timestamps, partial: map[byte][]byte{}}
	if head, err := br.Peek(8); err == nil && len(head) == 8 &&
		head[0] <= 2 && head[1] == 0 && head[2] == 0 && head[3] == 0 {
		s.mux = true
	}
	return s
}

// Next returns the next complete line, or io.EOF once the stream is exhausted.
func (s *dockerLogStream) Next() (LogLine, error) {
	for {
		if len(s.queue) > 0 {
			line := s.queue[0]
			s.queue = s.queue[1:]
			return line, nil
		}
		if s.done {
			return LogLine{}, io.EOF
		}
		var err error
		if s.mux {
			err = s.readFrame()
		} else {
			err = s.readRawLine()
		}
		if err != nil {
			s.done = true
			s.flushPartials()
			if err != io.EOF && len(s.queue) == 0 {
				return LogLine{}, err
			}
		}
	}
}

func (s *dockerLogStream) readFrame() error {
	var hdr [8]byte
	if _, err := io.ReadFull(s.br, hdr[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(hdr[4:8])
	payload := make([]byte, size)
	if _, err := io.ReadFull(s.br, payload); err != nil {
		return err
	}
	s.appendPayload(hdr[0], payload)
	return nil
}

func (s *dockerLogStream) readRawLine() error {
	raw, err := s.br.ReadBytes('\n')
	if len(raw) > 0 {
		s.appendPayload(1, raw)
	}
	return err
}

// appendPayload splits payload into lines, keeping an unterminated tail for the
// next frame of the same stream.
func (s *dockerLogStream) appendPayload(stream byte, payload []byte) {
	buf := append(s.partial[stream], payload...)
	for {
		idx := indexByte(buf, '\n')
		if idx < 0 {
			break
		}
		s.queue = append(s.queue, s.makeLine(stream, buf[:idx]))
		buf = buf[idx+1:]
	}
	if len(buf) == 0 {
		delete(s.partial, stream)
		return
	}
	s.partial[stream] = append([]byte(nil), buf...)
}

func (s *dockerLogStream) flushPartials() {
	for stream, buf := range s.partial {
		if len(buf) > 0 {
			s.queue = append(s.queue, s.makeLine(stream, buf))
		}
		delete(s.partial, stream)
	}
}

func (s *dockerLogStream) makeLine(stream byte, raw []byte) LogLine {
	msg := strings.TrimSuffix(string(raw), "\r")
	line := LogLine{Stream: streamName(stream), TS: time.Time{}}
	if s.timestamps {
		if idx := strings.IndexByte(msg, ' '); idx > 0 {
			if ts, err := time.Parse(time.RFC3339Nano, msg[:idx]); err == nil {
				line.TS = ts
				msg = msg[idx+1:]
			}
		}
	}
	if line.TS.IsZero() {
		line.TS = time.Now()
	}
	line.Msg = msg
	return line
}

func (s *dockerLogStream) Close() error {
	return s.rc.Close()
}

func streamName(b byte) string {
	switch b {
	case 2:
		return "stderr"
	case 0:
		return "stdin"
	default:
		return "stdout"
	}
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}
