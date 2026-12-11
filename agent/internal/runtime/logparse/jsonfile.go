package logparse

import (
	"encoding/json"
	"strings"
	"time"
)

// NewJSONFile returns a Parser for the Docker/nerdctl json-file driver, where
// each record is {"log":"...\n","stream":"stdout","time":"RFC3339Nano"}. The
// single trailing newline in "log" is removed. Records that are not valid JSON
// or lack a "log" key are emitted unchanged on stdout with a zero timestamp.
func NewJSONFile() Parser { return jsonFileParser{} }

type jsonFileParser struct{}

type jsonFileRecord struct {
	Log    *string `json:"log"`
	Stream string  `json:"stream"`
	Time   string  `json:"time"`
}

func (jsonFileParser) Feed(raw []byte) (Line, bool) {
	var rec jsonFileRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Log == nil {
		return Line{Stream: "stdout", Msg: string(raw)}, true
	}
	line := Line{Stream: rec.Stream, Msg: strings.TrimSuffix(*rec.Log, "\n")}
	if line.Stream == "" {
		line.Stream = "stdout"
	}
	if ts, err := time.Parse(time.RFC3339Nano, rec.Time); err == nil {
		line.TS = ts
	}
	return line, true
}

func (jsonFileParser) Flush() []Line { return nil }

func (jsonFileParser) Reset() {}
