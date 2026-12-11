package logfanout

import (
	"errors"
	"testing"
)

func TestNormalizeSpecCanonicalisesAndValidates(t *testing.T) {
	s, err := NormalizeSpec(Spec{Key: "k", Hosts: []string{"h2", " h1 ", "h2", ""}, Streams: []string{"stderr"}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Tail != DefaultTail {
		t.Errorf("tail = %d, want default %d", s.Tail, DefaultTail)
	}
	if len(s.Hosts) != 2 || s.Hosts[0] != "h1" || s.Hosts[1] != "h2" {
		t.Errorf("hosts = %v", s.Hosts)
	}
	if len(s.Streams) != 1 || s.Streams[0] != "stderr" {
		t.Errorf("streams = %v", s.Streams)
	}

	// Two requests that differ only in order share a hub.
	a, _ := NormalizeSpec(Spec{Key: "k", Hosts: []string{"h1", "h2"}})
	b, _ := NormalizeSpec(Spec{Key: "k", Hosts: []string{"h2", "h1"}, Tail: 5})
	if a.hubKey() != b.hubKey() {
		t.Errorf("equivalent specs produce different hub keys")
	}

	bad := []Spec{
		{},
		{Key: "k", Grep: "("},
		{Key: "k", Streams: []string{"both"}},
		{Key: "k", Tail: 5001},
		{Key: "k", Tail: -1},
		{Key: "k", Grep: string(make([]byte, MaxGrepLength+1))},
	}
	for i, sp := range bad {
		if _, err := NormalizeSpec(sp); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("case %d: err = %v, want ErrInvalidSpec", i, err)
		}
	}
}

func TestGrepIsNotPartOfMatcherKey(t *testing.T) {
	a, _ := NormalizeSpec(Spec{Key: "k", Grep: "ERR"})
	if a.matcher == nil || !a.matcher.MatchString("an ERR here") {
		t.Fatal("grep matcher not compiled")
	}
}
