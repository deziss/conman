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

// commandKeys are the object keys that hold a command line, as a list or as one string.
var commandKeys = map[string]bool{"Cmd": true, "cmd": true, "Args": true, "args": true, "Entrypoint": true,
	"entrypoint": true, "Command": true, "command": true, "Test": true}

// secretFlag matches a word such as --db-password, -token or API_KEY, with or without a value behind it.
var secretFlag = regexp.MustCompile(`(?i)^(-{0,2}[\w.-]*(?:pass|secret|token|credential|private|api[_-]?key)[\w.-]*)(=.*)?$`)

// secretInText matches the same inside a longer string, such as `sh -c "app --password x"`.
var secretInText = regexp.MustCompile(`(?i)((?:--?|\b)[\w.-]*(?:pass|secret|token|credential|private|api[_-]?key)[\w.-]*(?:=|\s+))("[^"]*"|'[^']*'|[^\s"']+)`)

// credentialsInURL matches the password part of scheme://user:password@host.
var credentialsInURL = regexp.MustCompile(`(\w://[^\s/:@]*):[^\s/]+@`)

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
			case commandKeys[k]:
				out[k] = maskCommand(val)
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
	case string:
		return credentialsInURL.ReplaceAllString(t, "$1:"+masked+"@")
	default:
		return v
	}
}

// maskCommand hides values given to secret-looking options. A command line can hold a secret in a form that no
// rule knows (mysql -pSECRET), so this lowers the risk and does not end it: the README says so.
func maskCommand(v any) any {
	switch t := v.(type) {
	case string:
		return maskSecrets(secretInText.ReplaceAllString(t, "${1}"+masked))
	case []any:
		out := make([]any, len(t))
		hideNext := false
		for i, item := range t {
			s, ok := item.(string)
			switch {
			case !ok:
				out[i] = maskSecrets(item)
				hideNext = false
			case hideNext && !strings.HasPrefix(s, "-"):
				out[i] = masked
				hideNext = false
			default:
				m := secretFlag.FindStringSubmatch(s)
				switch {
				case m == nil:
					out[i] = maskCommand(s)
				case m[2] != "":
					out[i] = m[1] + "=" + masked
				default:
					out[i] = s
				}
				hideNext = m != nil && m[2] == "" && strings.HasPrefix(s, "-")
			}
		}
		return out
	default:
		return maskSecrets(v)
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
