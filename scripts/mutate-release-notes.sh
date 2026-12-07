#!/usr/bin/env bash
# Mutation check: break the extractor in specific ways and confirm the suite
# notices. A test that passes against a deliberately broken script is not a
# test - and a check that "catches" every mutation because it cannot locate the
# script at all is worse than no check, because it looks like evidence. (The
# first version of this harness did exactly that.)
#
# So: prove the unmutated copy passes first, and only then judge the mutants.
# Run with: bash scripts/mutate.sh
set -uo pipefail
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH= cd -- "$here/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Reconstruct a repo-shaped tree: scripts/ beside CHANGELOG.md, which is how the
# extractor finds its input (it resolves .. from its own path).
mkdir -p "$work/scripts"
cp "$root/CHANGELOG.md" "$work/CHANGELOG.md"
cp "$here/release-notes.sh" "$here/release-notes.test.sh" "$work/scripts/"

if ! bash "$work/scripts/release-notes.test.sh" > "$work/baseline" 2>&1; then
    printf 'ABORT: the unmutated suite does not pass, so any "caught" is worthless\n'
    tail -5 "$work/baseline"
    exit 1
fi
printf 'baseline: unmutated suite passes (%s assertions)\n\n' \
    "$(grep -c '^ok' "$work/baseline")"

caught=0
weak=0
missed=0

# An assertion name the catch is expected to come from. Without this, a
# mutation that bricks the script entirely "gets caught" by the non-empty-body
# guard and looks like evidence while proving nothing about the behaviour under
# test - so a catch from the wrong assertion is reported as WEAK, not caught.
mutate() { # name, sed-expr, expected assertion
    local name=$1 expr=$2 expect=$3
    cp "$here/release-notes.sh" "$work/scripts/release-notes.sh"
    if ! sed -i.bak "$expr" "$work/scripts/release-notes.sh"; then
        printf 'BAD MUTATION  %-46s sed rejected the expression\n' "$name"
        missed=$((missed + 1))
        return
    fi
    rm -f "$work/scripts/release-notes.sh.bak"

    if bash "$work/scripts/release-notes.test.sh" > "$work/out" 2>&1; then
        printf 'NOT CAUGHT  %-46s suite still passed\n' "$name"
        missed=$((missed + 1))
        return
    fi

    local why
    why=$(grep '^NOT OK' "$work/out" | sed 's/^NOT OK - //' | cut -d'(' -f1 | tr '\n' ';')
    # Bash substring test, not `printf | grep -q`: see release-notes.test.sh on
    # why a positive grep is unreliable under pipefail.
    if [ "${why#*"$expect"}" != "$why" ]; then
        printf 'caught      %-46s %s\n' "$name" "$expect"
        caught=$((caught + 1))
    else
        printf 'WEAK CATCH  %-46s failed [%s], expected [%s]\n' "$name" "$why" "$expect"
        weak=$((weak + 1))
    fi
}

# Each mutation names the assertion that has to catch it. A mutation that bricks
# the script outright gets caught by the non-empty-body guard instead, which is
# not evidence about the behaviour being tested - that is reported as a WEAK
# catch, not a catch.
#
# 1. Ignore the end boundary: the section runs to the end of the file.
mutate "drop end boundary (bleeds into older releases)" \
    's|^\[ -n "\$end" \] .*|end=$(wc -l < "$changelog")|' \
    "stops at the next '## [' heading"

# 2. Emit the version heading in the body (only the body extractor's first such
#    line, so the title extractor is unaffected).
mutate "include the version heading in the body" \
    '0,/^    NR > s && NR < e {$/{s|^    NR > s && NR < e {|    NR >= s \&\& NR < e {|}' \
    "omits the version heading from the body"

# 3. Leave the release-title marker in the published notes. Only the `next` is
#    removed, so the marker line falls through to `print` - a precise mutation.
mutate "stop stripping the release-title marker" \
    's|next$|;|' \
    "strips the marker from the body"

# The whole-line anchor is what stops prose that merely *documents* the marker from
# being consumed as the title - the exact bug that would have eaten a bullet of this
# repo's own [Unreleased] entry. Both extractors share `marker_re`, so unanchoring
# that one definition is the honest way to mutate the rule.
mutate "match the release-title marker anywhere in the line" \
    's|^marker_re=.*$|marker_re="<!-- release-title:.*"|' \
    "prose alone is not mistaken for a marker"

# 4. Silently succeed when the changelog has no entry. This is the mutation that
#    matters most: shipping placeholder notes is the original bug.
mutate "tolerate a missing changelog section" \
    's|^    die "CHANGELOG.md has no.*|    body="placeholder"|' \
    "fails for a missing entry"

# 5. Accept a garbage version string. Neutralising the whole `if` (rather than
#    the grep) keeps valid versions working, so the catch has to come from the
#    malformed-version assertions and not from the extractor dying.
mutate "accept a malformed version" \
    's|^if ! printf|if false \&\& ! printf|' \
    "rejects malformed version"

# 6. An empty section publishes an empty release.
mutate 'allow an empty body' \
    's|^if \[ -z "\$body" \]; then|if false; then|' \
    "fails on an empty section"

# 7. Ignore the title marker, so titles silently degrade to vX.Y.Z.
mutate "ignore the release-title marker" \
    's|<!-- release-title:|<!-- NOPE |g' \
    "uses the release-title marker"

printf '\n%d caught, %d weak, %d missed\n' "$caught" "$weak" "$missed"
[ "$missed" -eq 0 ] && [ "$weak" -eq 0 ]
