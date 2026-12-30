package mcp

import (
	"fmt"
	"regexp"
	"strings"
)

const masked = "***"

// secretKey matches object keys whose string values are treated as secrets.
var secretKey = regexp.MustCompile(`(?i)pass|secret|token|credential|private|api[_-]?key`)

// envKeys are the object keys that hold a container's environment.
var envKeys = map[string]bool{"Env": true, "env": true, "Environment": true, "environment": true}

// maskSecrets returns v with environment values and secret-looking strings
// replaced by "***". Names stay, so a caller can still see which variables
// are set. It works on the generic JSON shape, so it covers every REST answer.
func maskSecrets(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			switch {
			case envKeys[k]:
				out[k] = maskEnv(val)
			case secretKey.MatchString(k) && isNonEmptyString(val):
				out[k] = masked
			default:
				out[k] = maskSecrets(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = maskSecrets(item)
		}
		return out
	default:
		return v
	}
}

// maskEnv keeps the variable names of "KEY=value" entries and hides the value.
func maskEnv(v any) any {
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			s, ok := item.(string)
			if !ok {
				out[i] = masked
				continue
			}
			name, _, found := strings.Cut(s, "=")
			if !found {
				out[i] = masked
				continue
			}
			out[i] = fmt.Sprintf("%s=%s", name, masked)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k := range t {
			out[k] = masked
		}
		return out
	default:
		return masked
	}
}

func isNonEmptyString(v any) bool {
	s, ok := v.(string)
	return ok && s != ""
}
