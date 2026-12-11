// Package logdriver implements conman's containerd binary log driver. containerd
// starts the driver with the container's stdout on fd 3, stderr on fd 4 and a
// wait fd 5 that must be closed once the driver is ready. The driver writes
// Docker json-file lines to <dir>/<namespace>/<id>.log, the same format the
// logparse json-file reader consumes.
package logdriver

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Subcommand is the argv[1] that selects the driver in the agent binary.
const Subcommand = "log-driver"

// entry is one json-file record, as Docker and nerdctl write them.
type entry struct {
	Log    string    `json:"log"`
	Stream string    `json:"stream"`
	Time   time.Time `json:"time"`
}

// Writer appends json-file entries to one container's log file. Write is safe
// for concurrent use: stdout and stderr copy in parallel.
type Writer struct {
	mu  sync.Mutex
	f   *os.File
	enc *json.Encoder
	now func() time.Time
}

// OpenWriter creates dir/ns and opens dir/ns/id.log for appending.
func OpenWriter(dir, ns, id string) (*Writer, error) {
	if ns == "" || id == "" {
		return nil, errors.New("log driver needs CONTAINER_NAMESPACE and CONTAINER_ID")
	}
	nsDir := filepath.Join(dir, ns)
	if err := os.MkdirAll(nsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(nsDir, id+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	return &Writer{f: f, enc: json.NewEncoder(f), now: time.Now}, nil
}

// Write appends one line. The line keeps its trailing newline, as json-file does.
func (w *Writer) Write(stream string, line []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.enc.Encode(entry{Log: string(line), Stream: stream, Time: w.now().UTC()})
}

// Close closes the file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.f.Close()
}

// copyLines reads r line by line into w until EOF. An unterminated final line
// is written as is.
func copyLines(r io.Reader, stream string, w *Writer) error {
	br := bufio.NewReaderSize(r, 32*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if werr := w.Write(stream, line); werr != nil {
				return werr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Serve runs the driver over the given streams. ready is called once the file
// is open; containerd starts the container after it returns. Serve returns when
// both streams reach EOF.
func Serve(dir, ns, id string, stdout, stderr io.Reader, ready func() error) error {
	w, err := OpenWriter(dir, ns, id)
	if err != nil {
		return err
	}
	defer w.Close()
	if ready != nil {
		if err := ready(); err != nil {
			return fmt.Errorf("signal ready: %w", err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = copyLines(stdout, "stdout", w) }()
	go func() { defer wg.Done(); errs[1] = copyLines(stderr, "stderr", w) }()
	wg.Wait()
	return errors.Join(errs...)
}
