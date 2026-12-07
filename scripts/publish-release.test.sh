#!/usr/bin/env bash
# Test scripts/publish-release.sh against a stub `gh`. Run with Git Bash:
#   bash scripts/publish-release.test.sh
#
# A broken release is invisible: CI goes green while `releases/latest` keeps
# serving the previous version, which is what happened for v1.5.0/v1.6.0. So the
# assertions are about the exact sequence of `gh` calls - create draft, upload
# assets, publish last - not just the exit code.
#
# Substring matching happens in bash, never `printf | grep -q`: under `pipefail`
# a positive grep whose match is early in a large body returns 141 (the writer
# dies of SIGPIPE), which reads as failure. See release-notes.test.sh.
set -uo pipefail

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
subject="$root/scripts/publish-release.sh"
pass=0
fail=0

ok() { printf 'ok   - %s\n' "$1"; pass=$((pass + 1)); }
not_ok() {
    printf 'NOT OK - %s\n' "$1"
    [ $# -gt 1 ] && printf '       %s\n' "$2"
    fail=$((fail + 1))
}
has() { [ "${1#*"$2"}" != "$1" ]; }
lacks() { ! has "$1" "$2"; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# --- the stub `gh` -----------------------------------------------------------
# Records every invocation (NUL-argument-separated, one line per call) in $CALLS.
# Whether a release "exists" and what its body says come from files, so each case
# sets up state without a network.
bin="$work/bin"
mkdir -p "$bin"
cat > "$bin/gh" <<'STUB'
#!/usr/bin/env bash
printf '%s\x1f' "$@" >> "$CALLS"
printf '\n' >> "$CALLS"
# Cumulative, never reset: the vacuity guard at the bottom needs a log that
# survives the cases that deliberately fail before reaching `gh`.
printf '%s\x1f' "$@" >> "$CALLS_ALL"
printf '\n' >> "$CALLS_ALL"
case "$1 $2" in
    "release view")
        [ -f "$STATE/exists" ] || exit 1
        case "$*" in
            *"--jq"*) cat "$STATE/body" 2>/dev/null || true ;;
        esac
        exit 0
        ;;
    "release create") : > "$STATE/created" ;;
    "release upload") : > "$STATE/uploaded" ;;
    "release edit")
        case "$*" in
            *"--draft=false"*) : > "$STATE/published" ;;
            *) : > "$STATE/edited" ;;
        esac
        ;;
esac
exit 0
STUB
chmod +x "$bin/gh"

# reset_state [body] [exists]
reset_state() {
    rm -rf "$work/state"
    mkdir -p "$work/state"
    : > "$work/calls"
    touch "$work/calls-all"
    if [ "${2:-}" = "exists" ]; then
        : > "$work/state/exists"
        printf '%s' "${1:-}" > "$work/state/body"
    fi
    CALLS="$work/calls"
    export CALLS CALLS_ALL="$work/calls-all" STATE="$work/state" \
        PATH="$bin:$PATH" GITHUB_REPOSITORY="octo/conman"
}

calls() { tr '\037' ' ' < "$work/calls"; }
ran() { [ -e "$work/state/$1" ]; }

# A changelog + packages the script can actually use.
setup_fixture() { # version
    rm -rf "$work/repo"
    mkdir -p "$work/repo/scripts" "$work/repo/dist"
    cp "$root/scripts/release-notes.sh" "$root/scripts/publish-release.sh" "$work/repo/scripts/"
    cat > "$work/repo/CHANGELOG.md" <<EOF
# Changelog

## [$1] - 2027-01-01
<!-- release-title: The one with a hook -->
### Added
- something new

## [1.0.0] - 2026-01-01
### Added
- something old
EOF
    printf 'deb\n' > "$work/repo/dist/conman_1.0.0_amd64.deb"
    printf 'rpm\n' > "$work/repo/dist/conman-1.0.0.x86_64.rpm"
}

# --- happy path: the release does not exist yet -------------------------------
setup_fixture 2.0.0
reset_state
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
c=$(calls)

if [ $rc -eq 0 ]; then ok "succeeds when all is well"; else not_ok "succeeds when all is well" "rc=$rc out=$out"; fi
if has "$c" "release create v2.0.0"; then
    ok "creates the release as v2.0.0"
else
    not_ok "creates the release as v2.0.0" "calls=$c"
fi
if ran created && ran uploaded && ran published; then
    ok "draft, upload and publish all happened"
else
    not_ok "draft, upload and publish all happened" "calls=$c"
fi

# Publishing must be the LAST call. If it ran before the upload, the release is
# briefly live with no packages and the documented `dpkg -i` URL 404s.
# The exact sequence, not merely "is the last call a publish": publishing before
# the upload leaves the release live with no packages so the documented `dpkg -i`
# URL 404s, and a reorder is invisible to a last-call check.
seq=$(printf '%s\n' "$c" | grep -o 'release \(create\|upload\|edit\)' | tr '\n' ' ')
pubs=$(printf '%s\n' "$c" | grep -c -- '--draft=false')
if [ "$seq" = "release create release upload release edit " ] && [ "$pubs" -eq 1 ]; then
    ok "calls happen in order: create, upload, publish once"
else
    not_ok "calls happen in order: create, upload, publish once" "seq=$seq pubs=$pubs calls=$c"
fi

# Notes must be this version's section: no marker, no older version's prose.
if has "$c" 'something new' && lacks "$c" 'release-title:' && lacks "$c" 'something old'; then
    ok "body is this version's CHANGELOG section only"
else
    not_ok "body is this version's CHANGELOG section only" "calls=$c"
fi
if has "$c" 'The one with a hook'; then ok "title comes from the marker"; else not_ok "title comes from the marker" "calls=$c"; fi
if has "$c" '--clobber'; then ok "uploads are idempotent (--clobber)"; else not_ok "uploads use --clobber" "calls=$c"; fi
if has "$c" '--latest'; then ok "stable version competes for the Latest badge"; else not_ok "stable version not marked latest" "calls=$c"; fi
if has "$c" 'conman_1.0.0_amd64.deb' && has "$c" 'conman-1.0.0.x86_64.rpm'; then
    ok "both packages attached"
else
    not_ok "both packages attached" "calls=$c"
fi

# --- a v-prefixed argument normalises to exactly one v ------------------------
setup_fixture 2.0.0
reset_state
bash "$work/repo/scripts/publish-release.sh" v2.0.0 >/dev/null 2>&1
if has "$(calls)" 'release create v2.0.0 '; then
    ok "accepts a leading v without doubling it"
else
    not_ok "accepts a leading v without doubling it" "calls=$(calls)"
fi

# --- prerelease tags must not win the Latest badge ----------------------------
setup_fixture 2.1.0-rc1
reset_state
bash "$work/repo/scripts/publish-release.sh" 2.1.0-rc1 >/dev/null 2>&1
c=$(calls)
if has "$c" '--prerelease' && lacks "$c" '--latest'; then
    ok "prerelease is flagged and kept off Latest"
else
    not_ok "prerelease is flagged and kept off Latest" "calls=$c"
fi

# --- the no-clobber rule ------------------------------------------------------
# A human edited the notes; a workflow_dispatch republish must not erase them.
setup_fixture 2.0.0
reset_state 'My hand-written notes about the thing' exists
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
c=$(calls)
if [ $rc -eq 0 ] && has "$out" 'leaving them as authored'; then
    ok "keeps human-authored notes"
else
    not_ok "keeps human-authored notes" "rc=$rc out=$out"
fi
if lacks "$c" 'something new'; then
    ok "does not overwrite human notes with the changelog"
else
    not_ok "does not overwrite human notes with the changelog" "calls=$c"
fi
# ...but the packages still get attached and it still ends published.
if ran uploaded && ran published; then
    ok "still uploads and publishes when notes are left alone"
else
    not_ok "still uploads and publishes when notes are left alone" "calls=$c"
fi

# The old workflow's placeholder is not "real notes": a republish of a legacy
# draft has to fix it, or the bug being fixed persists forever.
reset_state 'Automated build. Replace these notes with the CHANGELOG entry.' exists
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -eq 0 ] && has "$(calls)" 'something new' && ran published; then
    ok "replaces the legacy placeholder and publishes"
else
    not_ok "replaces the legacy placeholder and publishes" "rc=$rc out=$out calls=$(calls)"
fi

# An empty body is not "authored" either.
reset_state '' exists
if bash "$work/repo/scripts/publish-release.sh" 2.0.0 >/dev/null 2>&1 && has "$(calls)" 'something new'; then
    ok "fills in a release with an empty body"
else
    not_ok "fills in a release with an empty body" "calls=$(calls)"
fi

# --- failure paths ------------------------------------------------------------
# A missing changelog entry is the one that matters: it must stop the release.
setup_fixture 2.0.0
rm -f "$work/repo/CHANGELOG.md"
reset_state
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -ne 0 ] && [ ! -e "$work/state/published" ]; then
    ok "no changelog entry stops the release (nothing published)"
else
    not_ok "no changelog entry stops the release" "rc=$rc out=$out"
fi

setup_fixture 2.0.0
rm -f "$work/repo/dist/"*.deb "$work/repo/dist/"*.rpm
reset_state
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -ne 0 ] && [ ! -e "$work/state/created" ]; then
    ok "no packages on disk fails before any release is touched"
else
    not_ok "no packages on disk fails before any release is touched" "rc=$rc out=$out"
fi

# What the workflow actually does: `dist/*.deb` with no match is passed through as
# a literal string by bash, so the per-file check is the one that saves a release
# from being created with a bogus asset name. The glob check above cannot see this.
reset_state
out=$(cd "$work/repo" && bash scripts/publish-release.sh 2.0.0 'dist/*.deb' 'dist/*.rpm' 2>&1)
rc=$?
if [ $rc -ne 0 ] && has "$out" 'does not exist' && [ ! -e "$work/state/created" ]; then
    ok "an unmatched asset glob fails before any release is touched"
else
    not_ok "an unmatched asset glob fails before any release is touched" "rc=$rc out=$out"
fi

# --- the contract with release-notes.sh ---------------------------------------
# These stub the extractor rather than the changelog, because publish-release.sh
# must not trust whatever it is handed: a helper that exits 0 with a malformed
# dump would otherwise publish a release with no notes. Reaching these guards
# through the real release-notes.sh is impossible - it refuses those inputs - so a
# stub is the only way to prove the checks exist.
stub_extractor() { # body of the fake release-notes.sh, after the shebang
    cat > "$work/repo/scripts/release-notes.sh" <<EOF
#!/usr/bin/env bash
$1
EOF
}

setup_fixture 2.0.0
stub_extractor 'printf "TITLE=only a title\n"'
reset_state
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -ne 0 ] && has "$out" 'no body lines' && [ ! -e "$work/state/created" ]; then
    ok "an extractor with no body lines fails before any release is touched"
else
    not_ok "an extractor with no body lines fails before any release is touched" "rc=$rc out=$out"
fi

setup_fixture 2.0.0
stub_extractor 'printf "TITLE=\nsome prose\n"'
reset_state
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -ne 0 ] && has "$out" 'empty release title' && [ ! -e "$work/state/created" ]; then
    ok "an empty title fails before any release is touched"
else
    not_ok "an empty title fails before any release is touched" "rc=$rc out=$out"
fi

# Pins the invariant that publish-release.sh has exactly one "no notes" guard
# instead of two. Command substitution strips trailing newlines, so a dump with a
# newline in it always has something after it: "title then blank lines" arrives as
# a single line and is reported as *no body lines*. Asserting the message keeps a
# future edit from adding an unreachable `[ -n "$notes" ]` branch that would look
# like coverage while no test could enter it.
setup_fixture 2.0.0
stub_extractor 'printf "TITLE=a title\n\n\n"'
reset_state
out=$(bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -ne 0 ] && has "$out" 'no body lines' && [ ! -e "$work/state/created" ]; then
    ok "trailing blank lines count as no body, not as a separate empty-notes case"
else
    not_ok "trailing blank lines count as no body" "rc=$rc out=$out"
fi

setup_fixture 2.0.0
reset_state
bash "$work/repo/scripts/publish-release.sh" >/dev/null 2>&1
[ $? -ne 0 ] && ok "fails with no version argument" || not_ok "fails with no version argument"

out=$(env -u GITHUB_REPOSITORY CALLS="$work/calls" CALLS_ALL="$work/calls-all" \
    STATE="$work/state" PATH="$bin:$PATH" \
    bash "$work/repo/scripts/publish-release.sh" 2.0.0 2>&1)
rc=$?
if [ $rc -ne 0 ] && has "$out" 'GITHUB_REPOSITORY'; then
    ok "fails when GITHUB_REPOSITORY is unset"
else
    not_ok "fails when GITHUB_REPOSITORY is unset" "rc=$rc out=$out"
fi

# Vacuity guard: if the stub recorded nothing across the whole run, several
# assertions above would "pass" via their `lacks` checks. Uses the cumulative
# log because the last cases deliberately fail before `gh` is ever reached.
if [ -s "$work/calls-all" ]; then
    ok "stub recorded calls (nothing above passed vacuously)"
else
    not_ok "stub recorded calls" "the gh stub is not being reached"
fi

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
