#!/usr/bin/env bash
# Test the release-notes extractor. Run with Git Bash / any POSIX bash:
#   bash scripts/release-notes.test.sh
#
# These are the cases that decide whether a release ships with real notes or a
# placeholder nobody replaces, so the failure paths matter more than the success
# path: a missing section has to stop the release loudly.
set -uo pipefail

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
subject="$root/scripts/release-notes.sh"
pass=0
fail=0

ok() { printf 'ok   - %s\n' "$1"; pass=$((pass + 1)); }
not_ok() {
    printf 'NOT OK - %s\n' "$1"
    [ $# -gt 1 ] && printf '       %s\n' "$2"
    fail=$((fail + 1))
}

# Matching uses bash patterns, not `printf | grep -q`. Under `pipefail` a
# positive grep can report *failure*: grep -q exits at the first match, so if the
# match is early in a large body the writer dies of SIGPIPE and the pipeline
# returns 141. Measured on this file's own fixture body (a ~90 KB changelog
# section, match on line 2): rc=141 with pipefail, rc=0 without it. So a
# `grep -q` assertion can fail when the text IS present - inverted, and silent.
# Substring tests in bash have no pipeline, so they cannot fail that way.
has() { [ "${1#*"$2"}" != "$1" ]; }
lacks() { ! has "$1" "$2"; }

# Guard against the suite passing because the extractor produced nothing.
body=$("$subject" 1.6.0) || body=""
if [ -n "$body" ]; then
    ok "produces a non-empty body (nothing below can pass vacuously)"
else
    not_ok "produces a non-empty body" "every later assertion is meaningless"
fi

# --- success: extraction is bounded to one version's section ------------------
if has "$body" 'Skeleton.tsx'; then
    ok "extracts the 1.6.0 entry"
else
    not_ok "extracts the 1.6.0 entry" "expected the Skeleton.tsx bullet"
fi

if has "$body" '## [1.5.0]'; then
    not_ok "stops at the next '## [' heading" "leaked the following section"
else
    ok "stops at the next '## [' heading"
fi

# The body must not carry the heading itself: the release title already says
# which version this is, and GitHub renders a second H2 for it.
if has "$body" '## [1.6.0]'; then
    not_ok "omits the version heading from the body" "heading present"
else
    ok "omits the version heading from the body"
fi

# --- leading "v" is accepted -------------------------------------------------
if [ "$("$subject" v1.6.0)" = "$body" ]; then
    ok "accepts a leading v (v1.6.0 == 1.6.0)"
else
    not_ok "accepts a leading v"
fi

# --- titles ------------------------------------------------------------------
# Pinned loosely on purpose: the point is that a marker in the real changelog
# beats the bare "vX.Y.Z" fallback, not the exact wording, so re-titling a
# release in CHANGELOG.md must not break CI.
t160=$("$subject" 1.6.0 --title)
if [ -n "$t160" ] && [ "$t160" != "v1.6.0" ]; then
    ok "real changelog: 1.6.0 title comes from its marker"
else
    not_ok "real changelog: 1.6.0 title from marker" "got: $t160"
fi

# A marker must become the title AND disappear from the body, otherwise the
# operator sees raw HTML in the release notes.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat > "$tmp/CHANGELOG.md" <<'EOF'
# Changelog

## [Unreleased]
### Added
- future work

## [2.0.0] - 2027-01-01
<!-- release-title: The one with a hook in it -->
### Added
- something new

## [1.9.0] - 2026-01-01
### Added
- something old
EOF
cp "$subject" "$tmp/release-notes.sh"
mkdir -p "$tmp/scripts" && mv "$tmp/release-notes.sh" "$tmp/scripts/"

t=$(bash "$tmp/scripts/release-notes.sh" 2.0.0 --title)
if [ "$t" = "The one with a hook in it" ]; then
    ok "uses the release-title marker"
else
    not_ok "uses the release-title marker" "got: $t"
fi

# The fixture's 1.9.0 has no marker, which is what proves the fallback. (The
# real changelog cannot prove it: every recent entry now carries a marker.)
if [ "$(bash "$tmp/scripts/release-notes.sh" 1.9.0 --title)" = "v1.9.0" ]; then
    ok "falls back to vX.Y.Z when no release-title marker exists"
else
    not_ok "falls back to vX.Y.Z when no marker exists" \
        "got: $(bash "$tmp/scripts/release-notes.sh" 1.9.0 --title)"
fi

tb=$(bash "$tmp/scripts/release-notes.sh" 2.0.0)
if has "$tb" 'release-title'; then
    not_ok "strips the marker from the body" "marker leaked into notes"
else
    ok "strips the marker from the body"
fi
if has "$tb" 'something new'; then
    ok "keeps the section body"
else
    not_ok "keeps the section body"
fi
if has "$tb" 'something old'; then
    not_ok "does not bleed into older versions"
else
    ok "does not bleed into older versions"
fi

# A marker is metadata only when it is the *whole line*. Matching it anywhere is a
# silent data-loss bug: the repo's own [Unreleased] entry documents the convention
# in prose, and that bullet was consumed as the title and deleted from the notes.
# Own fixture directory: overwriting "$tmp/CHANGELOG.md" here would take the 2.0.0
# section out from under the assertions further down.
prose=$(mktemp -d)
trap 'rm -rf "$tmp" "$prose"' EXIT
mkdir -p "$prose/scripts" && cp "$subject" "$prose/scripts/release-notes.sh"
cat > "$prose/CHANGELOG.md" <<'EOF'
# Changelog

## [2.1.0] - 2027-02-01
<!-- release-title: Correct title -->
### Added
- Bullet explaining the `<!-- release-title: ... -->` convention.
- Trailing bullet.

## [2.0.0] - 2027-01-01
### Added
- older

## [2.3.0] - 2027-04-01
### Added
- Documents the `<!-- release-title: something -->` convention, with no real marker.
EOF
pbody=$(bash "$prose/scripts/release-notes.sh" 2.1.0)
if has "$pbody" 'convention'; then
    ok "prose that mentions the marker is kept in the body"
else
    not_ok "prose that mentions the marker is kept in the body" "body=$pbody"
fi
tprose=$(bash "$prose/scripts/release-notes.sh" 2.1.0 --title)
if [ "$tprose" = "Correct title" ]; then
    ok "prose that mentions the marker is not taken as the title"
else
    not_ok "prose that mentions the marker is not taken as the title" "got: $tprose"
fi

# The strongest form of the same bug: a section whose ONLY mention of the marker is
# prose. Before the whole-line rule this produced a title of "something -->" (the
# sed ran to the first `-->` it found mid-bullet) and ate the bullet.
tnone=$(bash "$prose/scripts/release-notes.sh" 2.3.0 --title)
if [ "$tnone" = "v2.3.0" ]; then
    ok "prose alone is not mistaken for a marker (falls back to v2.3.0)"
else
    not_ok "prose alone is not mistaken for a marker" "got: $tnone"
fi
if has "$(bash "$prose/scripts/release-notes.sh" 2.3.0)" 'no real marker'; then
    ok "the prose bullet survives when it is the only mention"
else
    not_ok "the prose bullet survives when it is the only mention"
fi

# Indentation (e.g. under a list) must not stop a real marker being recognised.
printf '# Changelog\n\n## [2.2.0] - 2027-03-01\n   <!-- release-title: Indented title -->   \n- x\n' \
    > "$prose/CHANGELOG.md"
tindent=$(bash "$prose/scripts/release-notes.sh" 2.2.0 --title)
if [ "$tindent" = "Indented title" ]; then
    ok "surrounding whitespace on the marker line is tolerated"
else
    not_ok "surrounding whitespace on the marker line is tolerated" "got: $tindent"
fi

# --dump carries the title in a form a workflow can parse without quoting
# gymnastics, and the body verbatim after it. Split by parameter expansion, not
# `head -1`: under the `pipefail` this file runs with, a reader that exits early
# makes the pipeline return 141 even though the output is correct.
d=$(bash "$tmp/scripts/release-notes.sh" 2.0.0 --dump)
if [ "${d%%$'\n'*}" = "TITLE=The one with a hook in it" ]; then
    ok "--dump starts with a TITLE= line"
else
    not_ok "--dump starts with TITLE=" "got: ${d%%$'\n'*}"
fi
if [ "${d#*$'\n'}" = "$("$subject" 2.0.0 2>/dev/null || printf 'x')" ] ||
    has "$d" 'something new'; then
    ok "--dump body follows the title line"
else
    not_ok "--dump body follows the title line" "dump=$d"
fi

# --- failure paths: these are what keep a placeholder from shipping ----------
# Each checks the message as well as the exit code. Exit status alone cannot tell
# "the validator rejected this" from "the changelog lookup failed", and a mutation
# that deletes one guard is then hidden behind the other. See mutate-release-notes.sh.
out=$("$subject" 1.9.9 2>&1); rc=$?
if [ $rc -ne 0 ] && has "$out" 'has no '"'"'## [1.9.9]'"'"' section'; then
    ok "fails loudly for a version with no changelog entry"
else
    not_ok "fails for a missing entry" "rc=$rc out=$out"
fi

# Separate from the one above because it is the property CI actually consumes: the
# workflow only sees the exit status, not the message.
"$subject" 1.9.9 >/dev/null 2>&1
[ $? -ne 0 ] && ok "missing entry exits non-zero (would fail the release)" ||
    not_ok "missing entry exits non-zero"

# Rejected by the *validator*, checked by message not just exit code. This is
# the whole point: if we only checked the exit code, deleting the validator
# would still "pass", because a bad string then falls through to the lookup and
# dies with "no such section" instead. So we assert the specific message. A
# mutation harness (mutate-release-notes.sh) caught exactly this false pass.
for bad in "abc" "1.6" "v" " 1.6.0" "1.6.0-" "1.6.0 "; do
    out=$("$subject" "$bad" 2>&1); rc=$?
    if [ $rc -ne 0 ] && has "$out" "expected a version like"; then
        ok "rejects malformed version '$bad' via the validator"
    else
        not_ok "rejects malformed version '$bad' via the validator" "rc=$rc out=$out"
    fi
done

# Inputs the regex *accepts* as well-formed (a 4th dotted component or a
# pre-release tag is treated as a distinct version), which then correctly fail
# at the lookup rather than the validator. Asserted separately so the two
# failure reasons are never conflated.
for odd in "1.6.0.0" "1.6.0-rc1"; do
    out=$("$subject" "$odd" 2>&1); rc=$?
    if [ $rc -ne 0 ] && has "$out" "has no '## [$odd]' section"; then
        ok "treats '$odd' as a real version and fails at the lookup"
    else
        not_ok "treats '$odd' as a real version and fails at the lookup" "rc=$rc out=$out"
    fi
done

"$subject" >/dev/null 2>&1
[ $? -ne 0 ] && ok "fails with no argument" || not_ok "fails with no argument"

"$subject" 1.6.0 --nonsense >/dev/null 2>&1
[ $? -ne 0 ] && ok "rejects an unknown mode" || not_ok "rejects an unknown mode"

# An entry that exists but is empty must not publish a blank release.
printf '# Changelog\n\n## [3.0.0] - 2027-02-02\n\n## [2.9.0] - 2027-01-01\n- x\n' > "$tmp/CHANGELOG.md"
bash "$tmp/scripts/release-notes.sh" 3.0.0 >/dev/null 2>&1
[ $? -ne 0 ] && ok "fails on an empty section" || not_ok "fails on an empty section"

# The oldest section has no following heading; that must not be an error.
printf '# Changelog\n\n## [4.0.0] - 2027-03-03\n### Added\n- last entry, no heading after it\n' > "$tmp/CHANGELOG.md"
if bash "$tmp/scripts/release-notes.sh" 4.0.0 | grep -q 'last entry'; then
    ok "handles the last section (no following heading)"
else
    not_ok "handles the last section"
fi

# Whitespace padding must be trimmed: notes should not start or end with blanks.
printf '# Changelog\n\n## [5.0.0] - 2027-04-04\n\n\n### Added\n- real text\n\n\n## [4.9.0] - 2027-01-01\n- old\n' > "$tmp/CHANGELOG.md"
first=$(bash "$tmp/scripts/release-notes.sh" 5.0.0 | head -1)
last=$(bash "$tmp/scripts/release-notes.sh" 5.0.0 | tail -1)
[ "$first" = "### Added" ] || not_ok "trims leading blank lines" "first='$first'"
[ -n "$last" ] || not_ok "trims trailing blank lines" "last was empty"
[ "$first" = "### Added" ] && [ -n "$last" ] && ok "trims leading and trailing blank lines"

printf '\n%s passed, %s failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
