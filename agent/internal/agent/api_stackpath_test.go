package agent

import "testing"

// Separator handling cannot be exercised by the host's filepath package alone:
// the agent is normally a Linux binary, where filepath.ToSlash leaves a Windows
// engine's backslashes untouched. These pin the translation itself instead.
func TestNormalizeStackPath(t *testing.T) {
	tests := []struct{ in, want string }{
		{`C:\proj\web`, `c/proj/web`},
		{`C:/proj/web`, `c/proj/web`},
		{`/srv/proj/web`, `srv/proj/web`},
		{`/srv/proj/web/`, `srv/proj/web`},
		{`srv\proj`, `srv/proj`},
		{`/single`, `single`},
		{`  /spaced/  `, `spaced`},
	}
	for _, tc := range tests {
		if got := normalizeStackPath(tc.in); got != tc.want {
			t.Errorf("normalizeStackPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A multi-character path segment must never be mistaken for a drive letter, or a
// Linux directory named e.g. `/ab/x` would be rewritten.
func TestNormalizeStackPathKeepsLongFirstSegments(t *testing.T) {
	if got := normalizeStackPath(`/ab/x`); got != `ab/x` {
		t.Errorf("normalizeStackPath(/ab/x) = %q, want ab/x", got)
	}
}
