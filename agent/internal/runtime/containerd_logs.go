package runtime

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"conman-agent/internal/runtime/logparse"
)

// logSource is where a containerd container's output was written. Sources are
// tried in order: CRI log_path, nerdctl json-file, conman's log driver.
type logSource struct {
	path   string
	format string
}

// conmanLogDriverArg is the argv key the binary:// log driver URI carries; its
// value is the output directory.
const conmanLogDriverArg = "log-driver"

// logSourceFor picks the file to read, or an ErrNotSupported with the reason.
func (c *ContainerdProvider) logSourceFor(ctx context.Context, id, ns string, labels map[string]string) (logSource, error) {
	if isCRIContainer(ns, labels) {
		if p := c.cri.logPath(ctx, id); p != "" {
			return logSource{path: p, format: logparse.FormatCRI}, nil
		}
	}
	if dir := labels[labelNerdctlState]; dir != "" {
		return logSource{path: filepath.Join(dir, id+"-json.log"), format: logparse.FormatJSONFile}, nil
	}
	if raw := labels[labelConmanLogURI]; raw != "" {
		if p, ok := conmanLogPath(raw, ns, id); ok {
			return logSource{path: p, format: logparse.FormatJSONFile}, nil
		}
	}
	return logSource{}, fmt.Errorf("%w: no log source for this container (not a CRI pod, nerdctl container or conman log-driver container)", ErrNotSupported)
}

// conmanLogPath resolves a binary://…/conman-agent?log-driver=<dir> URI to the
// file the driver writes: <dir>/<ns>/<id>.log.
func conmanLogPath(raw, ns, id string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "binary" {
		return "", false
	}
	dir := u.Query().Get(conmanLogDriverArg)
	if dir == "" {
		return "", false
	}
	return LogFilePath(dir, ns, id), true
}

// LogFilePath is where the conman log driver writes a container's json-file.
func LogFilePath(dir, ns, id string) string {
	return filepath.Join(dir, ns, id+".log")
}

// parseTail maps LogsOptions.Tail ("all", "" or a count) to logparse.Options.Tail.
func parseTail(tail string) int {
	if tail == "" || tail == "all" {
		return -1
	}
	n, err := strconv.Atoi(tail)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

// ContainerLogs streams a container's output from its log source.
func (c *ContainerdProvider) ContainerLogs(ctx context.Context, id string, opts LogsOptions) (LogStream, error) {
	ctr, nctx, ns, err := c.resolveCtx(ctx, id)
	if err != nil {
		return nil, err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return nil, err
	}
	src, err := c.logSourceFor(ctx, info.ID, ns, info.Labels)
	if err != nil {
		return nil, err
	}
	lo := logparse.Options{Tail: parseTail(opts.Tail), Follow: opts.Follow}
	if opts.Since != "" {
		ts, err := time.Parse(time.RFC3339Nano, opts.Since)
		if err != nil {
			return nil, fmt.Errorf("invalid since timestamp %q: %w", opts.Since, err)
		}
		lo.Since = ts
	}
	switch src.format {
	case logparse.FormatCRI:
		lo.Parser = logparse.NewCRI()
	default:
		lo.Parser = logparse.NewJSONFile()
	}
	r, err := logparse.OpenFollow(ctx, src.path, lo)
	if err != nil {
		return nil, err
	}
	return &logparseStream{r: r}, nil
}

// logparseStream adapts logparse.Reader to LogStream.
type logparseStream struct {
	r *logparse.Reader
}

func (s *logparseStream) Next() (LogLine, error) {
	l, err := s.r.Next()
	if err != nil {
		return LogLine{}, err
	}
	return LogLine{TS: l.TS, Stream: l.Stream, Msg: l.Msg}, nil
}

func (s *logparseStream) Close() error { return s.r.Close() }
