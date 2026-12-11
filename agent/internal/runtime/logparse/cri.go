package logparse

import (
	"sort"
	"strings"
	"time"
)

// NewCRI returns a Parser for the CRI log format used by kubelet and containerd:
//
//	<RFC3339Nano> <stdout|stderr> <P|F> <message>
//
// P fragments are buffered per stream and emitted as one Line, with the
// timestamp of the first fragment, when the F fragment arrives. Lines that do
// not match the format are emitted unchanged on stdout with a zero timestamp.
func NewCRI() Parser {
	return &criParser{partial: map[string]*criPartial{}}
}

type criPartial struct {
	ts  time.Time
	buf strings.Builder
}

type criParser struct {
	partial map[string]*criPartial
}

func (p *criParser) Feed(raw []byte) (Line, bool) {
	ts, stream, tag, msg, ok := parseCRI(raw)
	if !ok {
		return Line{Stream: "stdout", Msg: string(raw)}, true
	}
	pa := p.partial[stream]
	if tag == 'P' {
		if pa == nil {
			pa = &criPartial{ts: ts}
			p.partial[stream] = pa
		}
		pa.buf.WriteString(msg)
		return Line{}, false
	}
	if pa == nil {
		return Line{TS: ts, Stream: stream, Msg: msg}, true
	}
	delete(p.partial, stream)
	pa.buf.WriteString(msg)
	return Line{TS: pa.ts, Stream: stream, Msg: pa.buf.String()}, true
}

func (p *criParser) Flush() []Line {
	names := make([]string, 0, len(p.partial))
	for s := range p.partial {
		names = append(names, s)
	}
	sort.Strings(names)
	var out []Line
	for _, s := range names {
		pa := p.partial[s]
		out = append(out, Line{TS: pa.ts, Stream: s, Msg: pa.buf.String()})
		delete(p.partial, s)
	}
	return out
}

func (p *criParser) Reset() {
	p.partial = map[string]*criPartial{}
}

// parseCRI splits a CRI record into its parts. The message is everything after
// the tag and its following space, so it may be empty and may contain spaces.
func parseCRI(raw []byte) (time.Time, string, byte, string, bool) {
	s := string(raw)
	i := strings.IndexByte(s, ' ')
	if i <= 0 {
		return time.Time{}, "", 0, "", false
	}
	ts, err := time.Parse(time.RFC3339Nano, s[:i])
	if err != nil {
		return time.Time{}, "", 0, "", false
	}
	rest := s[i+1:]
	j := strings.IndexByte(rest, ' ')
	if j < 0 {
		return time.Time{}, "", 0, "", false
	}
	stream := rest[:j]
	if stream != "stdout" && stream != "stderr" {
		return time.Time{}, "", 0, "", false
	}
	rest = rest[j+1:]
	tagStr, msg := rest, ""
	if k := strings.IndexByte(rest, ' '); k >= 0 {
		tagStr, msg = rest[:k], rest[k+1:]
	}
	if tagStr != "P" && tagStr != "F" {
		return time.Time{}, "", 0, "", false
	}
	return ts, stream, tagStr[0], msg, true
}
