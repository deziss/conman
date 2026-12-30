package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxRESTBody caps what a REST answer may add to one tool result.
const maxRESTBody = 8 << 20

// restClient sends a tool's request through this app's own router.
type restClient struct {
	base string
	http *http.Client
}

func newRESTClient(base string) *restClient {
	return &restClient{base: base, http: &http.Client{Timeout: 30 * time.Second}}
}

// httpError is a REST answer that is not 2xx, already turned into a sentence
// the caller can act on. The server's own error text is not passed on.
type httpError struct{ msg string }

func (e *httpError) Error() string { return e.msg }

// do sends method to path with the caller's key and decodes a JSON answer.
func (c *restClient) do(ctx context.Context, method, path, key string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, nil)
	if err != nil {
		return errors.New("internal request error")
	}
	req.Header.Set("X-API-Key", key)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("conman could not complete the request; try again")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRESTBody))
	if err != nil {
		return errors.New("conman could not read the answer; try again")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return statusError(resp.StatusCode, body)
	}
	if out == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("conman returned an answer this tool cannot read")
	}
	return nil
}

// statusError maps a REST status to the message a caller can act on.
func statusError(code int, body []byte) error {
	switch {
	case code == http.StatusUnauthorized:
		return &httpError{"the API key was rejected; create a new key in your profile and use it"}
	case code == http.StatusForbidden && strings.Contains(string(body), "license_required"):
		return &httpError{"this needs a licence plan that includes the feature; check Settings > License"}
	case code == http.StatusForbidden:
		return &httpError{"your API key's user is not allowed to do this; ask an administrator for the right role"}
	case code == http.StatusNotFound:
		return &httpError{"not found: check host_id with list_hosts and container_id with list_containers"}
	case code == http.StatusBadRequest:
		return &httpError{"conman rejected the request; check the arguments"}
	default:
		return &httpError{fmt.Sprintf("conman could not complete the request (HTTP %d); try again later", code)}
	}
}

// escape makes a path segment out of a validated identifier.
func escape(s string) string { return url.PathEscape(s) }
