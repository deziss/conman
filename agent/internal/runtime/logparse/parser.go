// Package logparse parses container log files written in the CRI (kubelet and
// containerd) and Docker/nerdctl json-file formats, and follows them while they
// grow and rotate. It is stdlib-only and does not import the runtime package:
// the runtime converts Line into its own LogLine.
package logparse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// Format names understood by Detect and ParserFor.
const (
	FormatCRI      = "cri"
	FormatJSONFile = "jsonfile"
	FormatRaw      = "raw"
)

// Line is one logical log message.
type Line struct {
	TS     time.Time // zero when the source carried no usable timestamp
	Stream string    // "stdout" or "stderr"
	Msg    string
}

// Parser turns single records (one log file line, without its newline) into
// Lines. Parsers may buffer state, for example CRI partial fragments, so a
// Parser must not be shared between readers.
type Parser interface {
	// Feed consumes one record. ok is false when the record only buffered a
	// fragment that does not yet form a complete line.
	Feed(raw []byte) (line Line, ok bool)
	// Flush returns buffered fragments as lines. Call it once no more input is
	// expected for the buffered streams.
	Flush() []Line
	// Reset drops all buffered state.
	Reset()
}

// Detect guesses the format of a log file from its first line. It returns
// FormatJSONFile for a JSON object, FormatCRI for a CRI-tagged line, and
// FormatRaw otherwise (including empty input).
func Detect(firstLine []byte) string {
	t := bytes.TrimRight(firstLine, "\r")
	if len(t) > 0 && t[0] == '{' && json.Valid(t) {
		return FormatJSONFile
	}
	if _, _, _, _, ok := parseCRI(t); ok {
		return FormatCRI
	}
	return FormatRaw
}

// ParserFor returns a fresh Parser for a format name returned by Detect.
func ParserFor(format string) (Parser, error) {
	switch format {
	case FormatCRI:
		return NewCRI(), nil
	case FormatJSONFile:
		return NewJSONFile(), nil
	case FormatRaw:
		return NewRaw(), nil
	default:
		return nil, fmt.Errorf("logparse: unknown format %q", format)
	}
}

// NewRaw returns a Parser that treats every record as a message on stdout with
// no timestamp.
func NewRaw() Parser { return rawParser{} }

type rawParser struct{}

func (rawParser) Feed(raw []byte) (Line, bool) {
	return Line{Stream: "stdout", Msg: string(raw)}, true
}

func (rawParser) Flush() []Line { return nil }

func (rawParser) Reset() {}
