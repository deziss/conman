package runtime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/containerd/typeurl/v2"

	"conman-agent/internal/engine"

	runcoptions "github.com/containerd/containerd/api/types/runc/options"
)

// TestInstalledEngineMarshalsToShimTypeURL is the test that matters for the
// whole crun feature. containerd hands the shim the options blob as a
// typeurl.Any, and the shim only honours BinaryName when the blob decodes as
// containerd.runc.v2.Options. If the concrete type or its registration were
// wrong, this would compile, ship, and fail every container at create time with
// an error that says nothing about the engine.
func TestInstalledEngineMarshalsToShimTypeURL(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "crun")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "oci-engine.json")
	if err := engine.WriteRecord(rec, engine.Record{Name: "crun", Version: engine.CrunVersion, Path: bin, SystemdCgroup: true}); err != nil {
		t.Fatal(err)
	}

	binary, systemd, ok := engine.BinaryForTasks(rec)
	if !ok {
		t.Fatal("BinaryForTasks said no for a record that exists")
	}
	if binary != bin || !systemd {
		t.Fatalf("BinaryForTasks = (%q,%v), want (%q,true)", binary, systemd, bin)
	}

	any, err := typeurl.MarshalAny(&runcoptions.Options{BinaryName: binary, SystemdCgroup: true})
	if err != nil {
		t.Fatalf("shim options failed to marshal: %v", err)
	}
	// The URL says runc.v1 even though this is the *v2* shim, because the URL
	// comes from the protobuf package of api/types/runc/options, which was never
	// renamed. Asserted literally and non-obviously on purpose: the shim only
	// decodes what it registers, so a change here silently disables BinaryName and
	// every container goes back to exec'ing "runc".
	if want := "containerd.runc.v1.Options"; any.GetTypeUrl() != want {
		t.Errorf("type url = %q, want %q", any.GetTypeUrl(), want)
	}
	decoded, err := typeurl.UnmarshalAny(any)
	if err != nil {
		t.Fatalf("options we send do not decode: %v", err)
	}
	opts, isOptions := decoded.(*runcoptions.Options)
	if !isOptions {
		t.Fatalf("decoded as %T, want *runcoptions.Options", decoded)
	}
	if opts.BinaryName != bin || !opts.SystemdCgroup {
		t.Errorf("decoded = %+v, want BinaryName=%q SystemdCgroup=true", opts, bin)
	}
}

// TestNoEngineNamedWithoutARecord is the safety half: with nothing installed the
// agent must add no runtime option, so an operator's own containerd
// configuration stays in charge exactly as it was before this feature.
func TestNoEngineNamedWithoutARecord(t *testing.T) {
	if _, _, ok := engine.BinaryForTasks(""); ok {
		t.Error("empty record path must mean no engine named")
	}
	if _, _, ok := engine.BinaryForTasks(filepath.Join(t.TempDir(), "missing.json")); ok {
		t.Error("missing record file must mean no engine named")
	}

	// A corrupt record is treated as absent rather than fatal: an agent that
	// refused to start because a JSON file got truncated would be worse than one
	// that uses the host's default engine.
	dir := t.TempDir()
	bad := filepath.Join(dir, "oci-engine.json")
	if err := os.WriteFile(bad, []byte("{ truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := engine.BinaryForTasks(bad); ok {
		t.Error("a corrupt record must mean no engine named")
	}

	// Recorded, then deleted: naming the vanished path would blame conman for a
	// file someone else removed.
	bin := filepath.Join(dir, "crun")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "rec.json")
	if err := engine.WriteRecord(rec, engine.Record{Name: "crun", Path: bin}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := engine.BinaryForTasks(rec); !ok {
		t.Fatal("recorded engine should be named while its binary exists")
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := engine.BinaryForTasks(rec); ok {
		t.Error("a recorded engine whose binary is gone must not be named")
	}
}

// TestRecordRoundTrip guards the file that decides which binary every container
// created through conman execs.
func TestRecordRoundTrip(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "nested", "oci-engine.json")
	want := engine.Record{Name: "runc", Version: engine.RuncVersion, Path: "/usr/local/bin/runc"}
	if err := engine.WriteRecord(rec, want); err != nil {
		t.Fatal(err)
	}
	got, ok := engine.ReadRecord(rec)
	if !ok || got != want {
		t.Errorf("round trip = (%+v,%v), want %+v", got, ok, want)
	}
	// Windows has no engine to install, so the path is deliberately empty and
	// nothing must be written or read.
	if _, ok := engine.ReadRecord(""); ok {
		t.Error("empty path must read as absent")
	}
	if err := engine.WriteRecord("", want); err != nil {
		t.Errorf("WriteRecord(\"\") = %v, want a no-op", err)
	}
}
