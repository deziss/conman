package agent

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"

	"conman-agent/internal/paths"
	"conman-agent/pkg/protocol"
)

// bufferDir is the OS-specific state directory (see internal/paths).
var bufferDir = paths.BufferDir()

const (
	bufferFileName = "report-buffer.jsonl"
	maxBufferSize  = 100 // Max reports to buffer
)

// ReportBuffer provides on-disk buffering of failed report pushes.
// Reports are stored as JSON-lines in a single file. On successful push,
// the buffer is drained by re-sending buffered reports.
type ReportBuffer struct {
	mu   sync.Mutex
	path string
}

// NewReportBuffer creates a buffer, creating the directory if needed.
func NewReportBuffer() *ReportBuffer {
	os.MkdirAll(bufferDir, 0755)
	return &ReportBuffer{
		path: filepath.Join(bufferDir, bufferFileName),
	}
}

// Enqueue appends a failed report to the buffer file.
func (b *ReportBuffer) Enqueue(report protocol.AgentReport) {
	b.mu.Lock()
	defer b.mu.Unlock()

	// Check current buffer size
	count := b.countLocked()
	if count >= maxBufferSize {
		log.Printf("Report buffer full (%d/%d), dropping oldest", count, maxBufferSize)
		b.trimLocked()
	}

	f, err := os.OpenFile(b.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		log.Printf("Failed to open report buffer file: %v", err)
		return
	}
	defer f.Close()

	data, err := json.Marshal(report)
	if err != nil {
		log.Printf("Failed to marshal report for buffer: %v", err)
		return
	}

	f.Write(data)
	f.Write([]byte("\n"))
}

// Drain reads all buffered reports and clears the buffer.
// Returns nil if the buffer is empty or on read error.
func (b *ReportBuffer) Drain() []protocol.AgentReport {
	b.mu.Lock()
	defer b.mu.Unlock()

	lines := b.readLinesLocked()

	var reports []protocol.AgentReport
	for _, line := range lines {
		var report protocol.AgentReport
		if err := json.Unmarshal([]byte(line), &report); err != nil {
			continue // Skip malformed lines
		}
		reports = append(reports, report)
	}

	// Clear the buffer only after the reader handle has been released, and by
	// truncating rather than deleting: on Windows a file with a live handle
	// cannot be removed, so removing before the deferred Close() ran left the
	// drained reports on disk to be re-read (and duplicated) by later Enqueue
	// calls. Truncate-in-place behaves the same on Windows and POSIX.
	b.clearLocked()

	if len(reports) > 0 {
		log.Printf("Drained %d buffered reports", len(reports))
	}

	return reports
}

// Size returns the number of buffered reports.
func (b *ReportBuffer) Size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.countLocked()
}

func (b *ReportBuffer) countLocked() int {
	return len(b.readLinesLocked())
}

// maxLineSize is the largest single JSON line the buffer will read. It must be
// large enough that oversized lines are still counted, otherwise the max buffer
// size is never enforced.
const maxLineSize = 10 * 1024 * 1024

// readLinesLocked returns the raw buffer lines. The file handle is closed
// before returning so callers can safely replace or truncate the file, which
// is required on Windows where an open handle blocks removal.
// Caller must hold b.mu.
func (b *ReportBuffer) readLinesLocked() []string {
	f, err := os.Open(b.path)
	if err != nil {
		return nil
	}

	var lines []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxLineSize)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		log.Printf("Error reading report buffer file: %v", err)
	}

	if err := f.Close(); err != nil {
		log.Printf("Error closing report buffer file: %v", err)
	}
	return lines
}

// clearLocked empties the buffer file without leaving a stale reader handle
// open. Truncating in place is portable: unlike os.Remove it succeeds on
// Windows even when another handle briefly exists, and it keeps the file's
// ownership/permissions intact.
// Caller must hold b.mu.
func (b *ReportBuffer) clearLocked() {
	err := os.Truncate(b.path, 0)
	if err == nil || os.IsNotExist(err) {
		return
	}
	log.Printf("Failed to clear report buffer file: %v", err)
	// Stale lines may still be on disk; try removing as a last resort so a
	// poison record cannot permanently wedge the bounded buffer.
	if rmErr := os.Remove(b.path); rmErr != nil && !os.IsNotExist(rmErr) {
		log.Printf("Failed to remove report buffer file: %v", rmErr)
	}
}

// trimLocked removes the oldest entries to make room, keeping the newest half.
func (b *ReportBuffer) trimLocked() {
	lines := b.readLinesLocked()
	if len(lines) == 0 {
		return
	}

	// Keep the newest half
	keep := len(lines) / 2
	if keep < 1 {
		keep = 1
	}
	lines = lines[len(lines)-keep:]

	out, err := os.OpenFile(b.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		log.Printf("Failed to rewrite report buffer file: %v", err)
		return
	}
	defer out.Close()

	for _, line := range lines {
		out.WriteString(line + "\n")
	}
}
