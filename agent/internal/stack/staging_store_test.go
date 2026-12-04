package stack

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSweepOrphansRemovesStaleStaging(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	// Windows resolves os.TempDir() from TEMP/TMP rather than TMPDIR.
	t.Setenv("TEMP", tmp)
	t.Setenv("TMP", tmp)

	stale := filepath.Join(tmp, "conman-stack-git-111111")
	recent := filepath.Join(tmp, "conman-stack-git-222222")
	staleStage := filepath.Join(tmp, "conman-stack-stage-333333")
	foreign := filepath.Join(tmp, "someone-elses-work")
	for _, d := range []string{stale, recent, staleStage, foreign} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "payload.txt"), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	old := time.Now().Add(-2 * StagingTTL)
	for _, d := range []string{stale, staleStage} {
		if err := os.Chtimes(d, old, old); err != nil {
			t.Fatal(err)
		}
	}

	NewStagingStore().Close()

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a stale git staging root survived the startup sweep: err = %v", err)
	}
	if _, err := os.Stat(staleStage); !os.IsNotExist(err) {
		t.Errorf("a stale archive staging tree survived the startup sweep: err = %v", err)
	}
	// A tree another process may still be previewing must be left alone.
	if _, err := os.Stat(recent); err != nil {
		t.Errorf("a fresh staging tree was deleted: %v", err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("the sweep touched a directory it does not own: %v", err)
	}
}

// An abandoned preview has to disappear on its own: the two-step flow means a
// user can preview and simply never commit, and a git preview is a full clone.
func TestStagingExpiryRemovesWholeRoot(t *testing.T) {
	s := NewStagingStore()
	defer s.Close()

	root := t.TempDir()
	tree := filepath.Join(root, "stage")
	if err := os.MkdirAll(tree, 0755); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(tree, "docker-compose.yml")
	if err := os.WriteFile(payload, []byte("services: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// What a git preview registers: the staged tree, plus the parent root that also
	// holds the clone.
	id, err := s.Put(tree, root, "git", "main", "abc", "")
	if err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	e, ok := s.entries[id]
	if !ok {
		s.mu.Unlock()
		t.Fatal("Put did not register the entry")
	}
	e.expires = time.Now().Add(-time.Second)
	s.mu.Unlock()

	if _, ok := s.Get(id); ok {
		t.Fatal("an expired preview was still commitable")
	}
	if _, err := os.Stat(tree); !os.IsNotExist(err) {
		t.Errorf("the staged tree survived expiry: %v", err)
	}
	// This is the leak: the clone sat in the parent root and nothing removed it.
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the clone root survived expiry and is still on disk: %v", err)
	}
}

func TestStagingDropRemovesWholeRoot(t *testing.T) {
	s := NewStagingStore()
	defer s.Close()

	root := t.TempDir()
	tree := filepath.Join(root, "stage")
	if err := os.MkdirAll(tree, 0755); err != nil {
		t.Fatal(err)
	}
	id, err := s.Put(tree, root, "git", "main", "abc", "")
	if err != nil {
		t.Fatal(err)
	}
	s.Drop(id)

	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("the clone root survived Drop: %v", err)
	}
}

func TestStagingGetRejectsUnknownID(t *testing.T) {
	s := NewStagingStore()
	defer s.Close()
	if _, ok := s.Get("00000000000000000000000000000000"); ok {
		t.Error("an unknown import id was accepted")
	}
}
