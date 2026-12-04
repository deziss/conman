package stack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"golang.org/x/crypto/ssh"
)

// GitAuth carries credentials for one git operation. Nothing here is
// serialised: the server keeps the durable copy, and the agent only ever holds
// a short-lived value for the duration of a single clone or push. A private key
// that never touches disk cannot be read out of a stack directory or a backup.
type GitAuth struct {
	Username string
	Password string
	// PrivateKeyPEM is a PEM-encoded private key for ssh:// remotes.
	PrivateKeyPEM string
	Passphrase    string
}

// UsesSSH reports whether the auth should be presented over ssh.
func (a *GitAuth) UsesSSH() bool {
	return a != nil && strings.TrimSpace(a.PrivateKeyPEM) != ""
}

// Redact returns a copy whose secrets are erased. Callers keep the original
// alive only for the duration of one network call, and hand the redacted copy to
// anything that may be stored, logged or returned.
func (a *GitAuth) Redact() *GitAuth {
	if a == nil {
		return nil
	}
	return &GitAuth{Username: a.Username}
}

// String keeps a credential out of anything formatted with %v or %s. Without
// this, an error that wraps the auth, or a debug log of the request struct,
// prints a token.
func (a *GitAuth) String() string {
	if a == nil {
		return "<nil>"
	}
	return fmt.Sprintf("GitAuth{user:%q, password:%s, private_key:%s}",
		a.Username, secretState(a.Password), secretState(a.PrivateKeyPEM))
}

func secretState(s string) string {
	if strings.TrimSpace(s) == "" {
		return "absent"
	}
	return fmt.Sprintf("present(%d bytes)", len(s))
}

func (a *GitAuth) httpAuth() *githttp.BasicAuth {
	if a == nil || (a.Username == "" && a.Password == "") {
		return nil
	}
	user := a.Username
	if user == "" {
		// Token-only auth. GitHub, GitLab and Gitea all accept any username when
		// the password is a token, but an empty username makes some servers treat
		// the request as an anonymous probe and answer "auth unsupported" instead
		// of prompting.
		user = "git"
	}
	return &githttp.BasicAuth{Username: user, Password: a.Password}
}

func (a *GitAuth) sshAuth() (transport.AuthMethod, error) {
	if a == nil || strings.TrimSpace(a.PrivateKeyPEM) == "" {
		return nil, errors.New("ssh remotes require a private key; username and password authentication is not supported over ssh")
	}
	if err := ValidatePrivateKey(a.PrivateKeyPEM, a.Passphrase); err != nil {
		return nil, err
	}
	// No host-key pinning: a container-managed agent has no interactive way to
	// confirm a fingerprint on first contact. The channel stays encrypted and is
	// still authenticated by the key; the residual risk (an on-path attacker
	// impersonating the git host) is documented alongside the recommendation to
	// prefer https with a scoped token.
	return gitssh.NewPublicKeys("git", []byte(a.PrivateKeyPEM), a.Passphrase)
}

// ValidatePrivateKey checks a PEM private key is usable here *before* a network
// operation. Failing early with a specific reason beats a clone that dies
// halfway through with go-git's opaque "unable to authenticate".
func ValidatePrivateKey(pemStr, passphrase string) error {
	pem := []byte(pemStr)
	var (
		key ssh.Signer
		err error
	)
	if strings.TrimSpace(passphrase) != "" {
		key, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
		if err != nil {
			return fmt.Errorf("private key could not be decrypted with the supplied passphrase: %w", err)
		}
	} else {
		key, err = ssh.ParsePrivateKey(pem)
		if err != nil {
			// An encrypted key answered without a passphrase surfaces as a
			// generic parse failure; say what it actually is.
			if strings.Contains(string(pem), "ENCRYPTED") {
				return errors.New("private key is passphrase-protected; supply the passphrase")
			}
			return fmt.Errorf("could not parse private key: %w", err)
		}
	}
	if key.PublicKey().Type() == ssh.KeyAlgoDSA {
		return errors.New("DSA keys are not supported; use ed25519 or rsa")
	}
	return nil
}

// DefaultGitTimeout bounds a clone or push so an unreachable remote cannot pin
// an agent worker open indefinitely.
const DefaultGitTimeout = 120 * time.Second

// maxGitDepth keeps a "shallow" clone shallow even when a caller asks for more.
const maxGitDepth = 50

// ErrInvalidGitURL marks a rejection of the URL itself, as opposed to a failure
// contacting the repository. Handlers map it to 400 because only the caller can
// fix it.
var ErrInvalidGitURL = errors.New("invalid repository URL")

type urlValidationError struct{ msg string }

func (e *urlValidationError) Error() string { return e.msg }
func (e *urlValidationError) Unwrap() error { return ErrInvalidGitURL }

func urlError(format string, args ...any) error {
	return &urlValidationError{msg: fmt.Sprintf(format, args...)}
}

// ValidateGitURL rejects targets the agent must not contact. Cloning is the one
// place the agent makes an outbound connection on someone else's instruction, so
// it is also where SSRF and local-file exfiltration have to be considered.
func ValidateGitURL(raw string) error {
	u := strings.TrimSpace(raw)
	if u == "" {
		return urlError("repository URL is required")
	}
	if len(u) > 2048 {
		return urlError("repository URL is too long")
	}
	if strings.ContainsAny(u, "\n\r\x00") {
		return urlError("repository URL contains invalid characters")
	}

	lower := strings.ToLower(u)
	// file:// is allowed: it is how an operator points ConMan at a repository on
	// the same host (and how the tests exercise the transport). It cannot reach a
	// network service, so it adds no SSRF surface; the paths that are rejected are
	// the *scheme-less* ones, which are ambiguous about what they name.
	schemed := strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "git://") ||
		strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "file://")
	// scp-style syntax, e.g. git@github.com:org/repo.git
	scpStyle := !schemed && strings.Contains(u, "@") && strings.Contains(u, ":") && !strings.HasPrefix(u, "/")
	if !schemed && !scpStyle {
		return urlError("unsupported repository URL; use an http(s), ssh, git or file:// URL")
	}

	// Credentials embedded in the URL would end up in logs and in the stack's
	// provenance sidecar, which anyone allowed to view the stack can read.
	if scheme := strings.Index(u, "://"); scheme >= 0 {
		rest := u[scheme+3:]
		host := rest
		if slash := strings.Index(rest, "/"); slash >= 0 {
			host = rest[:slash]
		}
		if strings.Contains(host, "@") && strings.Contains(host, ":") {
			return urlError("remove the credentials from the repository URL and supply them as a credential instead")
		}
	}
	return nil
}

// redactURL strips userinfo so provenance and logs cannot carry a token even if
// a caller smuggled one into the URL.
func redactURL(raw string) string {
	i := strings.Index(raw, "://")
	if i < 0 {
		return raw
	}
	scheme, rest := raw[:i+3], raw[i+3:]
	host, path := rest, ""
	if slash := strings.Index(rest, "/"); slash >= 0 {
		host, path = rest[:slash], rest[slash:]
	}
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	return scheme + host + path
}

func validateGitRef(ref string) error {
	if ref == "" {
		return nil
	}
	if len(ref) > 255 {
		return errors.New("ref is too long")
	}
	if strings.ContainsAny(ref, "~^:?*[\\ ") || strings.Contains(ref, "..") ||
		strings.ContainsAny(ref, "\n\r\x00") ||
		strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") {
		return fmt.Errorf("invalid ref %q", ref)
	}
	for _, part := range strings.Split(ref, "/") {
		// A component starting with '-' is invalid per git's own rules and would
		// also read as a command-line flag to any tool that shells out.
		if part == "" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "-") || strings.HasSuffix(part, ".lock") {
			return fmt.Errorf("invalid ref %q", ref)
		}
	}
	return nil
}

// GitCloneOptions describes one clone request.
type GitCloneOptions struct {
	URL     string
	Ref     string
	Auth    *GitAuth
	Depth   int
	Subdir  string
	Timeout time.Duration
	// LocalRoots restricts file:// clones. Without it, "clone this URL" would be
	// a way to read any git repository on the host and download it back out
	// through export - the same information-disclosure path that directory import
	// closes with CONMAN_IMPORT_ROOTS.
	LocalRoots []string
}

// validateLocalGitURL checks a file:// target against the allow-list.
func validateLocalGitURL(u string, roots []string) error {
	if !strings.HasPrefix(strings.ToLower(u), "file://") {
		return nil
	}
	if len(roots) == 0 {
		return urlError("file:// repositories are disabled; only http(s), ssh and git URLs are accepted")
	}
	path := u[len("file://"):]
	// file:///c:/x and file://c:/x both show up in the wild.
	path = strings.TrimPrefix(path, "/")
	if len(path) >= 2 && path[1] == ':' {
		// Drive-qualified (Windows): "c:/repos/x" is already absolute.
		path = filepath.FromSlash(path)
	} else {
		// POSIX absolute path: "/srv/repos/x".
		path = filepath.FromSlash("/" + path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if real, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		abs = real
	}
	for _, root := range roots {
		if _, err := EnsureContained(root, abs); err == nil {
			return nil
		}
	}
	return fmt.Errorf("file:// repository %s is outside the allowed import roots", path)
}

// GitSource is a clone staged on disk, ready to be previewed.
type GitSource struct {
	// Dir is the directory to import: the working tree, or Subdir within it.
	Dir string
	URL string
	Ref string
	// Commit is the resolved SHA, recorded so a later import can report what
	// changed since the stack was last synced.
	Commit  string
	Cleaned bool
}

// CloneTo performs a shallow single-branch clone into dir.
//
// The .git directory is removed from the result: an imported stack is a
// deployment, not a checkout, and carrying a repository in would expose history
// and hooks to the compose build context (and double the size of every backup).
// Submodules are not fetched - a stack that needs one is a build pipeline, not a
// deployment unit.
func CloneTo(dir string, opts GitCloneOptions) (*GitSource, error) {
	if err := ValidateGitURL(opts.URL); err != nil {
		return nil, err
	}
	if err := validateLocalGitURL(opts.URL, opts.LocalRoots); err != nil {
		return nil, err
	}
	if _, err := ResolveContained(filepath.Dir(dir), filepath.Base(dir)); err != nil {
		return nil, err
	}
	if err := validateGitRef(opts.Ref); err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}
	depth := opts.Depth
	if depth <= 0 {
		depth = 1
	}
	if depth > maxGitDepth {
		depth = maxGitDepth
	}

	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(dir)

	cloneOnce := func(refName plumbing.ReferenceName) (*gogit.Repository, error) {
		o := &gogit.CloneOptions{
			URL:               opts.URL,
			Depth:             depth,
			SingleBranch:      true,
			RecurseSubmodules: gogit.NoRecurseSubmodules,
		}
		if refName != "" {
			o.ReferenceName = refName
		}
		if opts.Auth != nil {
			if opts.Auth.UsesSSH() {
				am, err := opts.Auth.sshAuth()
				if err != nil {
					return nil, err
				}
				o.Auth = am
			} else {
				o.Auth = opts.Auth.httpAuth()
			}
		}
		type res struct {
			repo *gogit.Repository
			err  error
		}
		ch := make(chan res, 1)
		go func() {
			r, err := gogit.PlainClone(dir, false, o)
			ch <- res{r, err}
		}()
		select {
		case got := <-ch:
			return got.repo, got.err
		case <-time.After(timeout):
			// The goroutine cannot be cancelled; the directory is removed below
			// and the stray writer ends up writing into a deleted tree. Returning
			// promptly matters more than reaping it.
			return nil, fmt.Errorf("clone timed out after %s", timeout)
		}
	}

	// A ref may name a branch or a tag, and go-git wants the fully-qualified
	// reference name. Guessing wrong is the most common reason a "clone this
	// repo" request fails, so try branch then tag before reporting.
	var attempts []plumbing.ReferenceName
	if opts.Ref == "" {
		attempts = []plumbing.ReferenceName{""}
	} else {
		attempts = []plumbing.ReferenceName{
			plumbing.NewBranchReferenceName(opts.Ref),
			plumbing.NewTagReferenceName(opts.Ref),
		}
	}

	var (
		repo *gogit.Repository
		err  error
	)
	for _, refName := range attempts {
		repo, err = cloneOnce(refName)
		if err == nil {
			break
		}
		_ = os.RemoveAll(dir)
		if isAuthOrMissingError(err) {
			break
		}
	}
	if err != nil {
		return nil, describeGitError(err, opts.Ref)
	}

	head, err := repo.Head()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("clone succeeded but the repository has no HEAD: %w", err)
	}
	commit := head.Hash().String()
	ref := head.Name().Short()
	if closer, ok := repo.Storer.(interface{ Close() error }); ok {
		_ = closer.Close()
	}

	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("failed to drop repository metadata: %w", err)
	}

	src := &GitSource{Dir: dir, URL: redactURL(opts.URL), Ref: ref, Commit: commit, Cleaned: true}
	if opts.Subdir != "" {
		sub, err := ResolveContained(dir, opts.Subdir)
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(sub)
		if err != nil {
			return nil, fmt.Errorf("subdirectory %q not found in the repository: %w", opts.Subdir, err)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("%q is not a directory in the repository", opts.Subdir)
		}
		src.Dir = sub
	}
	return src, nil
}

// ErrRefNotFound marks a git failure caused by a ref the caller named and the
// repository does not have. Handlers map it to 400: retrying identically cannot
// succeed, so it is the client's to correct.
var ErrRefNotFound = errors.New("unknown git reference")

// gitRefError explains a missing branch or tag while still unwrapping to both
// ErrRefNotFound and go-git's original error.
type gitRefError struct {
	ref string
	err error
}

func (e *gitRefError) Error() string {
	if e.ref == "" {
		return fmt.Sprintf("the repository has no commits: %v", e.err)
	}
	return fmt.Sprintf("branch or tag %q does not exist in the repository: %v", e.ref, e.err)
}

func (e *gitRefError) Unwrap() []error { return []error{ErrRefNotFound, e.err} }

// describeGitError turns go-git and transport errors into something an operator
// can act on. The raw error is wrapped so the detail is still available in logs.
func describeGitError(err error, ref string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gogit.ErrRepositoryAlreadyExists):
		return errors.New("the staging directory already exists; retry the import")
	case errors.Is(err, transport.ErrAuthenticationRequired), errors.Is(err, transport.ErrAuthorizationFailed):
		return fmt.Errorf("the remote rejected the credential, or the credential cannot read this repository: %w", err)
	case errors.Is(err, transport.ErrRepositoryNotFound), errors.Is(err, transport.ErrEmptyRemoteRepository):
		return fmt.Errorf("repository not found, or private and not readable with this credential: %w", err)
	case errors.Is(err, plumbing.ErrReferenceNotFound),
		errors.Is(err, gogit.ErrBranchNotFound),
		errors.Is(err, gogit.NoMatchingRefSpecError{}):
		return &gitRefError{ref: ref, err: err}
	default:
		return fmt.Errorf("git operation failed: %w", err)
	}
}

// GitPushOptions describes one push request.
type GitPushOptions struct {
	URL     string
	Ref     string
	Auth    *GitAuth
	Message string
	Author  string
	Email   string
	Force   bool
	Timeout time.Duration
	// LocalRoots restricts file:// targets, exactly as in GitCloneOptions. A push
	// to an arbitrary host path would overwrite a repository the operator never
	// agreed to publish.
	LocalRoots []string
}

// ErrNothingToPush is returned when the remote already matches the stack.
var ErrNothingToPush = errors.New("repository is already up to date")

// ErrNonFastForward marks a push the remote refused because its branch moved
// ahead. Handlers map it to 409: it is neither the agent's fault nor fixable by
// retrying, and the caller has a real choice to make (pull the remote changes in,
// or force-push and discard them).
var ErrNonFastForward = errors.New("the remote branch has commits this stack does not have; enable force push only if you intend to discard them")

// PushDir publishes a stack directory to a git remote and returns the new
// commit SHA.
//
// It works in a scratch clone rather than in the stack directory, so a failure
// can never leave the live stack holding a .git tree. If the remote branch
// exists its history is kept and one commit is added on top; only when the
// remote is empty or the branch is missing does it push an initial commit.
// Rewriting a repository the user pointed at is not something a deploy should do
// silently, which is also why Force defaults to false.
func PushDir(dir string, opts GitPushOptions) (string, error) {
	if err := ValidateGitURL(opts.URL); err != nil {
		return "", err
	}
	// A file:// push target is a write into a repository on this host, so it needs
	// the same allow-list a clone does - otherwise "export to git" is a way to
	// overwrite any repository the agent's user can reach.
	if err := validateLocalGitURL(opts.URL, opts.LocalRoots); err != nil {
		return "", err
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("stack directory not found: %w", err)
	}
	ref := opts.Ref
	if ref == "" {
		ref = "main"
	}
	if err := validateGitRef(ref); err != nil {
		return "", err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}

	work, err := os.MkdirTemp("", "conman-push-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	target := filepath.Join(work, "repo")

	var authMethod transport.AuthMethod
	if opts.Auth != nil {
		if opts.Auth.UsesSSH() {
			am, aerr := opts.Auth.sshAuth()
			if aerr != nil {
				return "", aerr
			}
			authMethod = am
		} else {
			authMethod = opts.Auth.httpAuth()
		}
	}

	repo, cloneErr := gogit.PlainClone(target, false, &gogit.CloneOptions{
		URL:               opts.URL,
		Depth:             1,
		SingleBranch:      true,
		ReferenceName:     plumbing.NewBranchReferenceName(ref),
		RecurseSubmodules: gogit.NoRecurseSubmodules,
		Auth:              authMethod,
	})
	if cloneErr != nil && isEmptyRemoteError(cloneErr) {
		// An empty remote or a missing branch cannot be cloned; start from an
		// initial commit instead of failing the whole export.
		if err := os.MkdirAll(target, 0755); err != nil {
			return "", err
		}
		repo, cloneErr = gogit.PlainInit(target, false)
		if cloneErr != nil {
			return "", cloneErr
		}
		if _, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{opts.URL}}); err != nil {
			return "", err
		}
		// HEAD must point at the target branch. PlainInit leaves it on go-git's
		// default (master), so without this the first commit is written to a
		// branch nobody asked for and the push of `ref` reports "already up to
		// date" while publishing nothing.
		if err := repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(ref))); err != nil {
			return "", fmt.Errorf("preparing the initial commit on %s: %w", ref, err)
		}
	} else if cloneErr != nil {
		return "", describeGitError(cloneErr, ref)
	}

	if err := replaceWorkingTree(target, dir); err != nil {
		return "", err
	}

	wt, err := repo.Worktree()
	if err != nil {
		return "", err
	}
	if err := wt.AddWithOptions(&gogit.AddOptions{All: true}); err != nil {
		return "", err
	}
	status, err := wt.Status()
	if err != nil {
		return "", err
	}
	if status.IsClean() {
		return "", ErrNothingToPush
	}

	author, email := opts.Author, opts.Email
	if author == "" {
		author = "ConMan"
	}
	if email == "" {
		email = "conman@localhost"
	}
	message := opts.Message
	if message == "" {
		message = "Update stack from ConMan"
	}
	hash, err := wt.Commit(message, &gogit.CommitOptions{
		Author:    &object.Signature{Name: author, Email: email, When: time.Now().UTC()},
		Committer: &object.Signature{Name: author, Email: email, When: time.Now().UTC()},
	})
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := repo.PushContext(ctx, &gogit.PushOptions{
		RemoteName: "origin",
		RefSpecs:   []config.RefSpec{config.RefSpec(fmt.Sprintf("+refs/heads/%s:refs/heads/%s", ref, ref))},
		Force:      opts.Force,
		Auth:       authMethod,
	}); err != nil {
		if errors.Is(err, gogit.NoErrAlreadyUpToDate) {
			return "", ErrNothingToPush
		}
		if isNonFastForward(err) {
			return "", ErrNonFastForward
		}
		return "", describeGitError(err, ref)
	}
	return hash.String(), nil
}

func isEmptyRemoteError(err error) bool {
	return errors.Is(err, transport.ErrEmptyRemoteRepository) ||
		errors.Is(err, gogit.ErrBranchNotFound) ||
		errors.Is(err, plumbing.ErrReferenceNotFound) ||
		// PushDir treats "the branch is not there yet" the same way as an empty
		// repository: it publishes an initial commit onto the requested branch,
		// which is what `git push -u origin new-branch` does.
		errors.Is(err, gogit.NoMatchingRefSpecError{}) ||
		strings.Contains(err.Error(), "remote repository is empty") ||
		strings.Contains(err.Error(), "repository empty")
}

// isAuthOrMissingError reports whether retrying with a different ref could not
// possibly help, so the branch/tag fallback loop should stop.
func isAuthOrMissingError(err error) bool {
	return errors.Is(err, transport.ErrAuthenticationRequired) ||
		errors.Is(err, transport.ErrAuthorizationFailed) ||
		errors.Is(err, transport.ErrRepositoryNotFound) ||
		errors.Is(err, transport.ErrEmptyRemoteRepository) ||
		strings.Contains(err.Error(), "authentication required") ||
		strings.Contains(err.Error(), "invalid credentials")
}

// isNonFastForward reports a rejected push caused by the remote branch moving
// ahead. go-git builds this error with fmt.Errorf rather than a sentinel, so it
// has to be matched on text.
func isNonFastForward(err error) bool {
	return err != nil && strings.Contains(err.Error(), "non-fast-forward update")
}

// replaceWorkingTree makes dest hold exactly the files in src, so what gets
// pushed is the stack and nothing else. dest's own .git metadata is preserved;
// nothing from src is allowed to overwrite it.
func replaceWorkingTree(dest, src string) error {
	destSlash := filepath.ToSlash(dest)
	var stale []string
	if err := filepath.Walk(dest, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil || path == dest {
			return nil
		}
		rel := strings.TrimPrefix(filepath.ToSlash(path), destSlash+"/")
		if fi.IsDir() {
			if rel == ".git" || strings.HasPrefix(rel, ".git/") {
				return filepath.SkipDir
			}
			return nil
		}
		stale = append(stale, rel)
		return nil
	}); err != nil {
		return err
	}
	for _, rel := range stale {
		if rel == ".git" || strings.HasPrefix(rel, ".git/") {
			continue
		}
		_ = os.Remove(filepath.Join(dest, filepath.FromSlash(rel)))
	}

	return filepath.Walk(src, func(path string, fi os.FileInfo, werr error) error {
		if werr != nil {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".git" || IsJunkPath(relSlash) || IsInternalStackFile(relSlash) {
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			// Directories are created on demand; symlinks are never pushed.
			return nil
		}
		safe, err := SafeRelativePath(relSlash)
		if err != nil {
			return err
		}
		target, err := ResolveContained(dest, safe)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return copyFileWithPerm(path, target, 0644)
	})
}
