package stack

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// StagingTTL is how long a previewed import stays commitable. Preview and commit
// are deliberately two calls - that is the dry-run-before-deploy step none of
// the comparable products offer - so the extracted tree has to survive between
// them. Anything older than this is assumed abandoned and swept.
const StagingTTL = 30 * time.Minute

type stagingEntry struct {
	dir  string
	kind string
	// cleanupRoot is removed when the entry is dropped or expires. Normally it is
	// dir, but a git import stages inside a temporary root that also holds the
	// clone, so the whole root has to go, not just the tree.
	cleanupRoot string
	ref         string
	commit      string
	rootPref    string
	expires     time.Time
}

// StagingStore keeps extracted-but-not-yet-committed imports on disk, keyed by
// an opaque id, so a preview can be reviewed and then committed without
// re-uploading the archive or re-cloning the repository.
//
// It is in-memory by design: after an agent restart the previews are gone, which
// is the safe outcome (a stale id cannot be used to commit a tree nobody has
// looked at, and nothing sensitive is persisted).
type StagingStore struct {
	mu      sync.Mutex
	entries map[string]*stagingEntry
	stop    chan struct{}
	once    sync.Once
}

// NewStagingStore returns a store and starts its sweeper. Call Close on shutdown.
func NewStagingStore() *StagingStore {
	s := &StagingStore{
		entries: make(map[string]*stagingEntry),
		stop:    make(chan struct{}),
	}
	s.sweepOrphans()
	go s.sweep()
	return s
}

// stagingPrefixes are the temporary directory prefixes an import creates, in
// os.MkdirTemp pattern form.
var stagingPrefixes = []string{"conman-stack-stage-", "conman-stack-git-"}

// sweepOrphans removes staging trees left by a previous run.
//
// Bookkeeping is deliberately in-memory, so after a crash or an upgrade the trees
// a preview left behind are unreachable and would sit in TMPDIR forever - the git
// ones hold a full clone. Anything younger than StagingTTL is left alone: a second
// agent sharing TMPDIR may be holding a preview that is still commitable.
func (s *StagingStore) sweepOrphans() {
	cutoff := time.Now().Add(-StagingTTL)
	for _, prefix := range stagingPrefixes {
		matches, err := filepath.Glob(filepath.Join(os.TempDir(), prefix+"*"))
		if err != nil {
			continue
		}
		for _, path := range matches {
			fi, err := os.Stat(path)
			if err != nil || !fi.IsDir() || fi.ModTime().After(cutoff) {
				continue
			}
			_ = os.RemoveAll(path)
		}
	}
}

// removeEntry deletes everything an entry owns.
//
// It removes cleanupRoot, not just dir: a git import stages inside a temporary
// root that also holds the clone, so deleting only the staged tree left the clone
// (the whole repository, history included) sitting in TMPDIR forever. Callers hold
// s.mu.
func (e *stagingEntry) remove() {
	_ = os.RemoveAll(e.cleanupRoot)
	if e.cleanupRoot != e.dir {
		_ = os.RemoveAll(e.dir)
	}
}

func (s *StagingStore) sweep() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.mu.Lock()
			now := time.Now()
			for id, e := range s.entries {
				if now.After(e.expires) {
					e.remove()
					delete(s.entries, id)
				}
			}
			s.mu.Unlock()
		}
	}
}

// Close stops the sweeper and removes every staged tree.
func (s *StagingStore) Close() {
	s.once.Do(func() { close(s.stop) })
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, e := range s.entries {
		e.remove()
		delete(s.entries, id)
	}
}

// Put registers an extracted tree and returns the id a later commit must pass.
// cleanupRoot is what gets deleted when the entry is dropped or expires; it may
// be an ancestor of dir (a git import stages inside a temp root that also holds
// the clone).
func (s *StagingStore) Put(dir, cleanupRoot, kind, ref, commit, rootPrefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := hex.EncodeToString(buf)

	dirClean := filepath.Clean(dir)
	if cleanupRoot == "" {
		cleanupRoot = dirClean
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= 32 {
		// Bound the disk a burst of previews can occupy; the oldest entries are
		// swept on the next tick regardless.
		return "", fmt.Errorf("too many pending imports (%d); retry shortly", len(s.entries))
	}
	s.entries[id] = &stagingEntry{
		dir:         dirClean,
		cleanupRoot: filepath.Clean(cleanupRoot),
		kind:        kind,
		ref:         ref,
		commit:      commit,
		rootPref:    rootPrefix,
		expires:     time.Now().Add(StagingTTL),
	}
	return id, nil
}

// Staged is a registered tree plus the metadata recorded at preview time.
type Staged struct {
	Dir        string
	Kind       string
	Ref        string
	Commit     string
	RootPrefix string
}

// Get returns a live staged import, or false when the id is unknown or expired.
func (s *StagingStore) Get(id string) (*Staged, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok || time.Now().After(e.expires) {
		if ok {
			e.remove()
			delete(s.entries, id)
		}
		return nil, false
	}
	if _, err := os.Stat(e.dir); err != nil {
		delete(s.entries, id)
		return nil, false
	}
	return &Staged{Dir: e.dir, Kind: e.kind, Ref: e.ref, Commit: e.commit, RootPrefix: e.rootPref}, true
}

// Drop removes a staged tree; commit calls this so an import cannot be applied
// twice from one preview.
func (s *StagingStore) Drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[id]; ok {
		e.remove()
		delete(s.entries, id)
	}
}
