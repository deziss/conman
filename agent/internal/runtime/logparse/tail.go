package logparse

import (
	"bytes"
	"context"
	"io"
	"os"
	"time"
)

const (
	pollInterval = 250 * time.Millisecond
	readChunk    = 32 * 1024
	tailChunk    = 64 * 1024
	maxFirstLine = 1 << 20
)

// Options controls OpenFollow.
type Options struct {
	// Tail selects how much existing content to emit. A negative value emits
	// the whole file. Zero emits nothing existing and starts at the end of the
	// file. A positive value emits the last N emitted Lines.
	Tail int
	// Since drops lines whose timestamp is before Since. Lines without a
	// timestamp are dropped whenever Since is set. The zero value disables it.
	Since time.Time
	// Follow keeps polling for appended data and rotation instead of returning
	// io.EOF at the end of the file.
	Follow bool
	// Parser decodes records. Nil auto-detects the format from the first line.
	Parser Parser
}

// Reader yields Lines from one log path. It is not safe for concurrent use.
type Reader struct {
	ctx    context.Context
	path   string
	follow bool
	since  time.Time
	parser Parser

	f       *os.File
	fi      os.FileInfo
	off     int64  // offset of the next read from f
	pending []byte // bytes read from f that do not yet end in '\n'
	queue   []Line
	closed  bool
}

// OpenFollow opens path and returns a Reader positioned according to opts.
// In follow mode it survives rotation by rename (the path is reopened and the
// retired file is drained first) and truncation (the file is re-read from 0).
func OpenFollow(ctx context.Context, path string, opts Options) (*Reader, error) {
	f, err := openTailable(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	r := &Reader{
		ctx:    ctx,
		path:   path,
		follow: opts.Follow,
		since:  opts.Since,
		parser: opts.Parser,
		f:      f,
		fi:     fi,
	}
	if r.parser == nil && fi.Size() > 0 {
		if r.parser, err = ParserFor(Detect(firstLine(f, fi.Size()))); err != nil {
			f.Close()
			return nil, err
		}
	}
	if err := r.seed(opts.Tail, fi.Size()); err != nil {
		f.Close()
		return nil, err
	}
	return r, nil
}

// Next returns the next line. It returns io.EOF when a non-follow reader is
// exhausted, and ctx.Err() after the context is cancelled, at which point the
// reader has closed its file.
func (r *Reader) Next() (Line, error) {
	for {
		if len(r.queue) > 0 {
			l := r.queue[0]
			r.queue = r.queue[1:]
			return l, nil
		}
		if r.closed {
			return Line{}, os.ErrClosed
		}
		if err := r.ctx.Err(); err != nil {
			r.Close()
			return Line{}, err
		}
		if err := r.pump(); err != nil {
			return Line{}, err
		}
		if len(r.queue) > 0 {
			continue
		}
		if !r.follow {
			r.finish()
			if len(r.queue) > 0 {
				continue
			}
			return Line{}, io.EOF
		}
		changed, err := r.checkFile()
		if err != nil {
			return Line{}, err
		}
		if changed {
			continue
		}
		select {
		case <-r.ctx.Done():
		case <-time.After(pollInterval):
		}
	}
}

// Close releases the underlying file. It is safe to call more than once.
func (r *Reader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	return r.f.Close()
}

// seed fills the queue with the tail requested by opts and sets the read
// position to size. The tail is parsed from a record boundary found by
// scanning backwards in chunks; the boundary moves further back until enough
// lines are produced, so CRI partials and filtering cannot cut the tail short.
func (r *Reader) seed(tail int, size int64) error {
	if tail < 0 {
		r.off = 0
		return nil
	}
	k := tail + 1
	var region []byte
	var consumed int
	for {
		start, err := tailStart(r.f, size, k)
		if err != nil {
			return err
		}
		if start, err = alignStart(r.f, start); err != nil {
			return err
		}
		region = make([]byte, size-start)
		n, err := r.f.ReadAt(region, start)
		if err != nil && err != io.EOF {
			return err
		}
		region = region[:n]
		if r.parser != nil {
			r.parser.Reset()
		}
		r.queue = nil
		consumed = r.feedRegion(region)
		if !r.follow && consumed < len(region) {
			// A non-follow reader treats the unterminated tail as the last record.
			r.feedRecord(trimCR(region[consumed:]))
			consumed = len(region)
		}
		if len(r.queue) >= tail || start == 0 {
			break
		}
		k *= 2
	}
	if len(r.queue) > tail {
		r.queue = r.queue[len(r.queue)-tail:]
	}
	if tail == 0 {
		r.queue = nil
	}
	r.pending = append([]byte(nil), region[consumed:]...)
	r.off = size
	return nil
}

// feedRegion feeds every '\n'-terminated record in region and returns the
// offset just past the last one.
func (r *Reader) feedRegion(region []byte) int {
	consumed := 0
	for {
		i := bytes.IndexByte(region[consumed:], '\n')
		if i < 0 {
			return consumed
		}
		r.feedRecord(trimCR(region[consumed : consumed+i]))
		consumed += i + 1
	}
}

// pump reads everything currently available from the file and feeds complete
// records. Bytes after the last newline stay in pending.
func (r *Reader) pump() error {
	buf := make([]byte, readChunk)
	for {
		n, err := r.f.ReadAt(buf, r.off)
		if n > 0 {
			r.off += int64(n)
			r.pending = append(r.pending, buf[:n]...)
			r.splitPending()
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (r *Reader) splitPending() {
	for {
		i := bytes.IndexByte(r.pending, '\n')
		if i < 0 {
			return
		}
		rec := trimCR(r.pending[:i])
		r.pending = r.pending[i+1:]
		r.feedRecord(rec)
	}
}

// finish emits the unterminated remainder and any parser fragments. It is only
// used when no more data is expected: non-follow EOF, or a file that was
// finalised by rotation.
func (r *Reader) finish() {
	if len(r.pending) > 0 {
		rec := trimCR(r.pending)
		r.pending = nil
		r.feedRecord(rec)
	}
	if r.parser != nil {
		for _, l := range r.parser.Flush() {
			r.accept(l)
		}
	}
}

func (r *Reader) feedRecord(rec []byte) {
	if r.parser == nil {
		p, _ := ParserFor(Detect(rec)) // Detect only returns known formats
		r.parser = p
	}
	if l, ok := r.parser.Feed(rec); ok {
		r.accept(l)
	}
}

func (r *Reader) accept(l Line) {
	if !r.since.IsZero() && (l.TS.IsZero() || l.TS.Before(r.since)) {
		return
	}
	r.queue = append(r.queue, l)
}

// checkFile handles rotation and truncation while following. It reports
// whether the reader switched files, so the caller can read the new file
// without sleeping.
func (r *Reader) checkFile() (bool, error) {
	if fi, err := os.Stat(r.path); err == nil && !os.SameFile(fi, r.fi) {
		return r.rotate(), nil
	}
	if st, err := r.f.Stat(); err == nil && st.Size() < r.off {
		// Truncated in place: the bytes we were reading are gone, so drop the
		// partial record and start over from the top.
		r.pending = nil
		r.off = 0
		if r.parser != nil {
			for _, l := range r.parser.Flush() {
				r.accept(l)
			}
		}
		return true, nil
	}
	return false, nil
}

// rotate switches to a new file at the path. The retired file is drained
// before it is closed, and its unterminated final line is emitted because the
// rotator has finished writing it. Parser state is kept, so a CRI P fragment
// may continue into the new file. It returns false when the path cannot be
// opened yet; the caller polls again.
func (r *Reader) rotate() bool {
	nf, err := openTailable(r.path)
	if err != nil {
		return false
	}
	nfi, err := nf.Stat()
	if err != nil {
		nf.Close()
		return false
	}
	r.pump()
	if len(r.pending) > 0 {
		rec := trimCR(r.pending)
		r.pending = nil
		r.feedRecord(rec)
	}
	r.f.Close()
	r.f, r.fi, r.off = nf, nfi, 0
	return true
}

// tailStart returns the offset just after the k-th newline counting back from
// the end of the file, or 0 when there are fewer than k newlines. It reads the
// file backwards in chunks.
func tailStart(f *os.File, size int64, k int) (int64, error) {
	count := 0
	end := size
	for end > 0 {
		start := end - tailChunk
		if start < 0 {
			start = 0
		}
		buf := make([]byte, end-start)
		n, err := f.ReadAt(buf, start)
		if err != nil && err != io.EOF {
			return 0, err
		}
		buf = buf[:n]
		for i := len(buf) - 1; i >= 0; i-- {
			if buf[i] == '\n' {
				count++
				if count == k {
					return start + int64(i) + 1, nil
				}
			}
		}
		end = start
	}
	return 0, nil
}

// alignStart moves start back over immediately preceding CRI P records. A
// P/F group that straddles start would otherwise lose its head and produce a
// truncated line. Only the directly preceding run of P records is followed, so
// a P/F pair on one stream interleaved with another stream's F record is not
// covered; CRI partials are rare (lines over the 16 KiB kubelet limit).
func alignStart(f *os.File, start int64) (int64, error) {
	for start > 0 {
		prev, err := previousRecordStart(f, start)
		if err != nil {
			return 0, err
		}
		rec := make([]byte, start-1-prev)
		if _, err := f.ReadAt(rec, prev); err != nil && err != io.EOF {
			return 0, err
		}
		if _, _, tag, _, ok := parseCRI(trimCR(rec)); !ok || tag != 'P' {
			return start, nil
		}
		start = prev
	}
	return start, nil
}

// previousRecordStart returns the offset of the record that ends with the
// newline at start-1. It scans backwards in chunks.
func previousRecordStart(f *os.File, start int64) (int64, error) {
	end := start - 1 // the newline terminating the previous record
	for end > 0 {
		from := end - tailChunk
		if from < 0 {
			from = 0
		}
		buf := make([]byte, end-from)
		n, err := f.ReadAt(buf, from)
		if err != nil && err != io.EOF {
			return 0, err
		}
		buf = buf[:n]
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			return from + int64(i) + 1, nil
		}
		end = from
	}
	return 0, nil
}

// firstLine returns the bytes of the first line of f, capped at maxFirstLine.
func firstLine(f *os.File, size int64) []byte {
	var out []byte
	buf := make([]byte, 4096)
	for off := int64(0); off < size && len(out) < maxFirstLine; {
		n, err := f.ReadAt(buf, off)
		if n > 0 {
			if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
				return append(out, buf[:i]...)
			}
			out = append(out, buf[:n]...)
			off += int64(n)
		}
		if err != nil {
			break
		}
	}
	return out
}

func trimCR(b []byte) []byte {
	return bytes.TrimSuffix(b, []byte{'\r'})
}
