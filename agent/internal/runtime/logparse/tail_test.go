package logparse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func testCtx(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx, cancel
}

// readAll drains a non-follow reader.
func readAll(t *testing.T, r *Reader) []Line {
	t.Helper()
	var out []Line
	for {
		l, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		out = append(out, l)
	}
}

// nextN reads exactly n lines from a follow reader.
func nextN(t *testing.T, r *Reader, n int) []Line {
	t.Helper()
	var out []Line
	for len(out) < n {
		l, err := r.Next()
		if err != nil {
			t.Fatalf("Next after %d lines: %v", len(out), err)
		}
		out = append(out, l)
	}
	return out
}

func msgs(lines []Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Msg
	}
	return out
}

func assertMsgs(t *testing.T, got []Line, want ...string) {
	t.Helper()
	g := msgs(got)
	if strings.Join(g, "|") != strings.Join(want, "|") {
		t.Fatalf("messages = %q, want %q", g, want)
	}
}

// expectNoMore checks that nothing else arrives within d, then stops the reader.
func expectNoMore(t *testing.T, r *Reader, cancel context.CancelFunc, d time.Duration) {
	t.Helper()
	type res struct {
		l   Line
		err error
	}
	ch := make(chan res, 1)
	go func() {
		l, err := r.Next()
		ch <- res{l, err}
	}()
	select {
	case got := <-ch:
		if got.err == nil {
			t.Fatalf("unexpected extra line %+v", got.l)
		}
		if !errors.Is(got.err, context.Canceled) && !errors.Is(got.err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", got.err)
		}
	case <-time.After(d):
		cancel()
		<-ch
	}
}

func TestOpenMissingFile(t *testing.T) {
	ctx, _ := testCtx(t)
	if _, err := OpenFollow(ctx, filepath.Join(t.TempDir(), "nope.log"), Options{Tail: -1}); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestNonFollowAllCRIWithPartialsAndUnterminatedTail(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, strings.Join([]string{
		"2026-12-10T10:00:00Z stdout F one",
		"2026-12-10T10:00:01Z stdout P two-",
		"2026-12-10T10:00:02Z stderr F err",
		"2026-12-10T10:00:03Z stdout F part",
		"2026-12-10T10:00:04Z stdout P ial-",
		"2026-12-10T10:00:05Z stdout F joined",
		"2026-12-10T10:00:06Z stdout F last-no-newline",
	}, "\n"))
	r, err := OpenFollow(ctx, path, Options{Tail: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := readAll(t, r)
	assertMsgs(t, got, "one", "err", "two-part", "ial-joined", "last-no-newline")
}

func TestNonFollowUnterminatedPartialFlushed(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "2026-12-10T10:00:00Z stdout P dangling")
	r, err := OpenFollow(ctx, path, Options{Tail: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, readAll(t, r), "dangling")
}

func TestRawModeAllZeroTS(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "raw.log")
	writeFile(t, path, "plain one\r\n{\"log\":\"not parsed\"}\n\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := readAll(t, r)
	assertMsgs(t, got, "plain one", `{"log":"not parsed"}`, "")
	for _, l := range got {
		if !l.TS.IsZero() || l.Stream != "stdout" {
			t.Errorf("line %+v: want zero TS and stdout", l)
		}
	}
}

func TestAutoDetectFormats(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name    string
		content string
		want    []string
	}{
		{"cri", "2026-12-10T10:00:00Z stdout F a\n2026-12-10T10:00:01Z stdout P b\n2026-12-10T10:00:02Z stdout F c\n", []string{"a", "bc"}},
		{"jsonfile", `{"log":"a\n","stream":"stdout","time":"2026-12-10T10:00:00Z"}` + "\n" + `{"log":"b\n","stream":"stderr","time":"2026-12-10T10:00:01Z"}` + "\n", []string{"a", "b"}},
		{"raw", "a\nb\n", []string{"a", "b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := testCtx(t)
			path := filepath.Join(dir, tc.name+".log")
			writeFile(t, path, tc.content)
			r, err := OpenFollow(ctx, path, Options{Tail: -1})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			assertMsgs(t, readAll(t, r), tc.want...)
		})
	}
}

func TestEmptyFileAutoDetectsOnFirstRecord(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "empty.log")
	writeFile(t, path, "")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	appendTo(t, path, `{"log":"json\n","stream":"stdout","time":"2026-12-10T10:00:00Z"}`+"\n")
	l := nextN(t, r, 1)[0]
	if l.Msg != "json" || l.TS.IsZero() {
		t.Fatalf("got %+v, want parsed json line", l)
	}
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestTailNWithPartials(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, strings.Join([]string{
		"2026-12-10T10:00:00Z stdout F one",
		"2026-12-10T10:00:01Z stdout P two-a",
		"2026-12-10T10:00:01Z stdout F two-b",
		"2026-12-10T10:00:02Z stdout F three",
		"2026-12-10T10:00:03Z stdout F four",
	}, "\n")+"\n")

	cases := []struct {
		tail int
		want []string
	}{
		{1, []string{"four"}},
		{2, []string{"three", "four"}},
		{3, []string{"two-atwo-b", "three", "four"}},
		{4, []string{"one", "two-atwo-b", "three", "four"}},
		{10, []string{"one", "two-atwo-b", "three", "four"}},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("tail=%d", tc.tail), func(t *testing.T) {
			r, err := OpenFollow(ctx, path, Options{Tail: tc.tail})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			assertMsgs(t, readAll(t, r), tc.want...)
		})
	}
}

func TestTailZeroNonFollowEmpty(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "a\nb\n")
	r, err := OpenFollow(ctx, path, Options{Tail: 0, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, readAll(t, r))
}

// Tail must read backwards in chunks: the file here is several chunks long and
// the requested tail sits at the very end, with a CRI partial spanning a chunk
// boundary near the tail.
func TestTailLargeFile(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "big.log")
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&b, "2026-12-10T10:00:00Z stdout F line-%05d\n", i)
	}
	big := strings.Repeat("x", 150*1024)
	b.WriteString("2026-12-10T10:00:01Z stdout P " + big[:100*1024] + "\n")
	b.WriteString("2026-12-10T10:00:02Z stdout F " + big[100*1024:] + "END\n")
	for i := 0; i < 3; i++ {
		fmt.Fprintf(&b, "2026-12-10T10:00:03Z stdout F tail-%d\n", i)
	}
	writeFile(t, path, b.String())

	// Last four emitted lines: the joined partial and the three tail lines.
	r, err := OpenFollow(ctx, path, Options{Tail: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := readAll(t, r)
	if len(got) != 4 {
		t.Fatalf("got %d lines, want 4", len(got))
	}
	if got[0].Msg != big+"END" {
		t.Errorf("joined partial: len %d, want %d", len(got[0].Msg), len(big)+3)
	}
	assertMsgs(t, got[1:], "tail-0", "tail-1", "tail-2")
}

func TestSinceFilter(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, strings.Join([]string{
		"2026-12-10T10:00:00Z stdout F a",
		"2026-12-10T10:00:01Z stdout F b",
		"2026-12-10T10:00:02Z stdout F c",
		"2026-12-10T10:00:03Z stdout F d",
	}, "\n")+"\n")
	since := time.Date(2026, 12, 10, 10, 0, 2, 0, time.UTC)

	r, err := OpenFollow(ctx, path, Options{Tail: -1, Since: since})
	if err != nil {
		t.Fatal(err)
	}
	assertMsgs(t, readAll(t, r), "c", "d")
	r.Close()

	r, err = OpenFollow(ctx, path, Options{Tail: 1, Since: since})
	if err != nil {
		t.Fatal(err)
	}
	assertMsgs(t, readAll(t, r), "d")
	r.Close()

	r, err = OpenFollow(ctx, path, Options{Tail: 1, Since: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	assertMsgs(t, readAll(t, r))
	r.Close()
}

func TestSinceDropsZeroTimestampLines(t *testing.T) {
	ctx, _ := testCtx(t)
	path := filepath.Join(t.TempDir(), "raw.log")
	writeFile(t, path, "no-ts-1\nno-ts-2\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Since: time.Unix(0, 1), Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, readAll(t, r))
}

func TestFollowAppendAndPartialAcrossReads(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "2026-12-10T10:00:00Z stdout F start\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, nextN(t, r, 1), "start")

	// One record split over three writes, then a P/F pair whose fragments are
	// also split across writes. Only the joined pair should be emitted.
	appendTo(t, path, "2026-12-10T10:00:01Z stdout P hel")
	time.Sleep(300 * time.Millisecond)
	appendTo(t, path, "lo\n2026-12-10T10:00:02Z stdout F ")
	time.Sleep(300 * time.Millisecond)
	appendTo(t, path, "world\n")
	l := nextN(t, r, 1)[0]
	if l.Msg != "helloworld" {
		t.Fatalf("Msg = %q, want helloworld", l.Msg)
	}
	if want := time.Date(2026, 12, 10, 10, 0, 1, 0, time.UTC); !l.TS.Equal(want) {
		t.Errorf("TS = %v, want first fragment %v", l.TS, want)
	}
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestFollowJSONRecordSplitAcrossWrites(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "j.log")
	writeFile(t, path, "")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	appendTo(t, path, `{"log":"hel`)
	time.Sleep(300 * time.Millisecond)
	appendTo(t, path, `lo\n","stream":"stdout","time":"2026-12-10T10:00:00Z"}`+"\n")
	l := nextN(t, r, 1)[0]
	if l.Msg != "hello" || l.TS.IsZero() {
		t.Fatalf("got %+v", l)
	}
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestFollowTailZeroSkipsExisting(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "old-1\nold-2\n")
	r, err := OpenFollow(ctx, path, Options{Tail: 0, Follow: true, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	appendTo(t, path, "new-1\n")
	assertMsgs(t, nextN(t, r, 1), "new-1")
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestFollowTailPartialLastLine(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "a\nb")
	r, err := OpenFollow(ctx, path, Options{Tail: 1, Follow: true, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, nextN(t, r, 1), "a")
	appendTo(t, path, "c\n")
	assertMsgs(t, nextN(t, r, 1), "bc")
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestFollowTruncate(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "a\nb\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, nextN(t, r, 2), "a", "b")

	writeFile(t, path, "c\n")
	assertMsgs(t, nextN(t, r, 1), "c")
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

// Rename rotation, as kubelet and containerd do: the active file is renamed
// to .1 and a fresh file is created at the original path. Lines written to the
// retired file after the rename, and lines in the new file, must all appear
// exactly once and in order.
func TestFollowRenameRotation(t *testing.T) {
	ctx, cancel := testCtx(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "0.log")
	writeFile(t, path, "1\n2\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, nextN(t, r, 2), "1", "2")

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	// The rotator may still write to the retired file before it reopens.
	appendTo(t, path+".1", "late\n")
	time.Sleep(300 * time.Millisecond) // new path does not exist yet
	writeFile(t, path, "3\n4\n")
	assertMsgs(t, nextN(t, r, 3), "late", "3", "4")
	appendTo(t, path, "5\n")
	assertMsgs(t, nextN(t, r, 1), "5")
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestFollowRenameRotationExactlyOnce(t *testing.T) {
	ctx, cancel := testCtx(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "0.log")
	writeFile(t, path, "a1\na2\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	assertMsgs(t, nextN(t, r, 2), "a1", "a2")

	// Rename, write to the retired file and create the new one in one burst,
	// so the reader sees the switch only after everything is on disk.
	appendTo(t, path, "a3\n")
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendTo(t, path+".1", "a4\n")
	writeFile(t, path, "b1\n")
	assertMsgs(t, nextN(t, r, 3), "a3", "a4", "b1")
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestFollowRotationKeepsCRIPartial(t *testing.T) {
	ctx, cancel := testCtx(t)
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "2026-12-10T10:00:00Z stdout P ab\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	time.Sleep(50 * time.Millisecond)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "2026-12-10T10:00:01Z stdout F cd\n")
	assertMsgs(t, nextN(t, r, 1), "abcd")
	expectNoMore(t, r, cancel, 300*time.Millisecond)
}

func TestContextCancelClosesReader(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "x\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Follow: true, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	assertMsgs(t, nextN(t, r, 1), "x")

	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err = r.Next()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Next err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("Next took %v to notice cancellation", time.Since(start))
	}
	if !r.closed {
		t.Error("reader not closed after cancellation")
	}
	if err := r.Close(); err != nil {
		t.Errorf("second Close = %v, want nil", err)
	}
	if _, err := r.Next(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Next after close = %v, want os.ErrClosed", err)
	}
}

func TestContextAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path := filepath.Join(t.TempDir(), "0.log")
	writeFile(t, path, "x\n")
	r, err := OpenFollow(ctx, path, Options{Tail: -1, Parser: NewRaw()})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Next(); !errors.Is(err, context.Canceled) {
		t.Errorf("Next = %v, want context.Canceled", err)
	}
}
