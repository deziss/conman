package logparse

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 10, 0, 0, 123456789, time.UTC)

func feedOne(t *testing.T, p Parser, raw string) Line {
	t.Helper()
	l, ok := p.Feed([]byte(raw))
	if !ok {
		t.Fatalf("Feed(%q) buffered, want a line", raw)
	}
	return l
}

func TestCRIFeedTable(t *testing.T) {
	const ts = "2026-12-10T10:00:00.123456789Z"
	tests := []struct {
		name string
		in   string
		want Line
	}{
		{"stdout F", ts + " stdout F hello", Line{TS: t0, Stream: "stdout", Msg: "hello"}},
		{"stderr F", ts + " stderr F boom", Line{TS: t0, Stream: "stderr", Msg: "boom"}},
		{"empty msg with trailing space", ts + " stdout F ", Line{TS: t0, Stream: "stdout", Msg: ""}},
		{"empty msg without trailing space", ts + " stdout F", Line{TS: t0, Stream: "stdout", Msg: ""}},
		{"msg keeps inner spaces", ts + " stdout F a b  c ", Line{TS: t0, Stream: "stdout", Msg: "a b  c "}},
		{"msg with JSON payload", ts + ` stdout F {"k": "v"}`, Line{TS: t0, Stream: "stdout", Msg: `{"k": "v"}`}},
		{"no fractional seconds", "2026-12-10T10:00:00Z stdout F x", Line{TS: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC), Stream: "stdout", Msg: "x"}},
		{"malformed: plain text", "garbage line", Line{Stream: "stdout", Msg: "garbage line"}},
		{"malformed: bad tag", ts + " stdout X msg", Line{Stream: "stdout", Msg: ts + " stdout X msg"}},
		{"malformed: bad stream", ts + " stdin F msg", Line{Stream: "stdout", Msg: ts + " stdin F msg"}},
		{"malformed: bad timestamp", "notatime stdout F msg", Line{Stream: "stdout", Msg: "notatime stdout F msg"}},
		{"malformed: missing tag", ts + " stdout", Line{Stream: "stdout", Msg: ts + " stdout"}},
		{"malformed: empty", "", Line{Stream: "stdout", Msg: ""}},
		{"malformed: leading space", " " + ts + " stdout F x", Line{Stream: "stdout", Msg: " " + ts + " stdout F x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewCRI()
			l, ok := p.Feed([]byte(tc.in))
			if !ok {
				t.Fatalf("Feed buffered a complete or malformed line")
			}
			if !l.TS.Equal(tc.want.TS) || l.TS.IsZero() != tc.want.TS.IsZero() {
				t.Errorf("TS = %v, want %v", l.TS, tc.want.TS)
			}
			if l.Stream != tc.want.Stream || l.Msg != tc.want.Msg {
				t.Errorf("got (%q, %q), want (%q, %q)", l.Stream, l.Msg, tc.want.Stream, tc.want.Msg)
			}
		})
	}
}

func TestCRIPartialJoin(t *testing.T) {
	p := NewCRI()
	if _, ok := p.Feed([]byte("2026-12-10T10:00:00Z stdout P abc")); ok {
		t.Fatal("P fragment should buffer")
	}
	if l := feedOne(t, p, "2026-12-10T10:00:05Z stderr F other"); l.Stream != "stderr" || l.Msg != "other" {
		t.Fatalf("interleaved stderr line = %+v", l)
	}
	if _, ok := p.Feed([]byte("2026-12-10T10:00:01Z stdout P def")); ok {
		t.Fatal("second P fragment should buffer")
	}
	l := feedOne(t, p, "2026-12-10T10:00:02Z stdout F ghi")
	if l.Msg != "abcdefghi" {
		t.Errorf("joined Msg = %q, want abcdefghi", l.Msg)
	}
	want := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	if !l.TS.Equal(want) {
		t.Errorf("joined TS = %v, want first fragment %v", l.TS, want)
	}
	if got := p.Flush(); len(got) != 0 {
		t.Errorf("Flush after completion = %+v, want none", got)
	}
}

func TestCRIPartialWithEmptyFinal(t *testing.T) {
	p := NewCRI()
	p.Feed([]byte("2026-12-10T10:00:00Z stdout P xy"))
	l := feedOne(t, p, "2026-12-10T10:00:00Z stdout F")
	if l.Msg != "xy" {
		t.Errorf("Msg = %q, want xy", l.Msg)
	}
}

func TestCRIFlushAndReset(t *testing.T) {
	p := NewCRI()
	p.Feed([]byte("2026-12-10T10:00:00Z stderr P err-part"))
	p.Feed([]byte("2026-12-10T10:00:00Z stdout P out-part"))
	got := p.Flush()
	if len(got) != 2 {
		t.Fatalf("Flush returned %d lines, want 2", len(got))
	}
	if got[0].Stream != "stderr" || got[0].Msg != "err-part" || got[1].Stream != "stdout" || got[1].Msg != "out-part" {
		t.Errorf("Flush order/content = %+v", got)
	}
	if again := p.Flush(); len(again) != 0 {
		t.Errorf("second Flush = %+v, want none", again)
	}

	p.Feed([]byte("2026-12-10T10:00:00Z stdout P stale"))
	p.Reset()
	if l := feedOne(t, p, "2026-12-10T10:00:01Z stdout F fresh"); l.Msg != "fresh" {
		t.Errorf("after Reset Msg = %q, want fresh", l.Msg)
	}
}

func TestJSONFileFeedTable(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Line
	}{
		{
			"stdout with nanos",
			`{"log":"hi\n","stream":"stdout","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stdout", Msg: "hi"},
		},
		{
			"stderr",
			`{"log":"boom\n","stream":"stderr","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stderr", Msg: "boom"},
		},
		{
			"no trailing newline kept as is",
			`{"log":"no-nl","stream":"stdout","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stdout", Msg: "no-nl"},
		},
		{
			"only the single trailing newline is trimmed",
			`{"log":"a\n\n","stream":"stdout","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stdout", Msg: "a\n"},
		},
		{
			"empty log",
			`{"log":"\n","stream":"stdout","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stdout", Msg: ""},
		},
		{
			"escapes decoded",
			`{"log":"tab\there \"q\"\n","stream":"stdout","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stdout", Msg: "tab\there \"q\""},
		},
		{
			"bad time gives zero TS",
			`{"log":"x\n","stream":"stdout","time":"yesterday"}`,
			Line{Stream: "stdout", Msg: "x"},
		},
		{
			"missing stream defaults to stdout",
			`{"log":"x\n","time":"2026-12-10T10:00:00.123456789Z"}`,
			Line{TS: t0, Stream: "stdout", Msg: "x"},
		},
		{
			"malformed JSON emitted raw",
			`{"log":`,
			Line{Stream: "stdout", Msg: `{"log":`},
		},
		{
			"missing log key emitted raw",
			`{"stream":"stdout"}`,
			Line{Stream: "stdout", Msg: `{"stream":"stdout"}`},
		},
		{
			"non-object emitted raw",
			`[1,2]`,
			Line{Stream: "stdout", Msg: `[1,2]`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := feedOne(t, NewJSONFile(), tc.in)
			if !l.TS.Equal(tc.want.TS) || l.TS.IsZero() != tc.want.TS.IsZero() {
				t.Errorf("TS = %v, want %v", l.TS, tc.want.TS)
			}
			if l.Stream != tc.want.Stream || l.Msg != tc.want.Msg {
				t.Errorf("got (%q, %q), want (%q, %q)", l.Stream, l.Msg, tc.want.Stream, tc.want.Msg)
			}
		})
	}
}

func TestJSONFileFlushIsEmpty(t *testing.T) {
	p := NewJSONFile()
	if got := p.Flush(); len(got) != 0 {
		t.Errorf("Flush = %+v, want none", got)
	}
}

func TestRawFeed(t *testing.T) {
	for _, in := range []string{"plain text", `{"log":"looks like json"}`, "", "2026-12-10T10:00:00Z stdout F not-cri-here"} {
		l := feedOne(t, NewRaw(), in)
		if !l.TS.IsZero() || l.Stream != "stdout" || l.Msg != in {
			t.Errorf("Feed(%q) = %+v, want zero TS, stdout, msg unchanged", in, l)
		}
	}
	p := NewRaw()
	if got := p.Flush(); got != nil {
		t.Errorf("Flush = %+v, want nil", got)
	}
	p.Reset()
}

func TestDetect(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"2026-12-10T10:00:00.1Z stdout F hello", FormatCRI},
		{"2026-12-10T10:00:00Z stderr P partial", FormatCRI},
		{"2026-12-10T10:00:00Z stdout F", FormatCRI},
		{"2026-12-10T10:00:00Z stdout F hi\r", FormatCRI},
		{`{"log":"x\n","stream":"stdout","time":"2026-12-10T10:00:00Z"}`, FormatJSONFile},
		{"{not json", FormatRaw},
		{"", FormatRaw},
		{"just some text", FormatRaw},
		{"2026-12-10T10:00:00Z stdout X msg", FormatRaw},
		{"2026-12-10T10:00:00Z stdin F msg", FormatRaw},
		{"2026-12-10 10:00:00 stdout F msg", FormatRaw},
	}
	for _, tc := range tests {
		if got := Detect([]byte(tc.in)); got != tc.want {
			t.Errorf("Detect(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParserFor(t *testing.T) {
	for _, f := range []string{FormatCRI, FormatJSONFile, FormatRaw} {
		p, err := ParserFor(f)
		if err != nil || p == nil {
			t.Errorf("ParserFor(%q) = %v, %v", f, p, err)
		}
	}
	if _, err := ParserFor("syslog"); err == nil {
		t.Error("ParserFor(unknown) returned no error")
	}
}
