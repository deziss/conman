#!/usr/bin/env bash
# Mutation-test scripts/publish-release.test.sh: break publish-release.sh in the
# ways that matter and check the suite notices.
#   bash scripts/mutate-publish-release.sh
#
# A suite that passes because the subject is missing, broken, or never reached is
# worthless, so this aborts unless the *unmutated* suite passes first, and treats a
# catch from the wrong assertion as WEAK rather than as success. That distinction is
# what found a false pass in the release-notes suite: an exit-code-only assertion
# can be satisfied by an entirely different failure.
set -uo pipefail

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Reconstruct a repo-shaped tree so the script's own repo-root resolution from $0
# still works; copying only the script would test nothing.
mkdir -p "$work/scripts"
cp "$here/publish-release.sh" "$here/release-notes.sh" "$here/publish-release.test.sh" "$work/scripts/"
cat > "$work/CHANGELOG.md" <<'EOF'
# Changelog

## [2.0.0] - 2027-01-01
<!-- release-title: The one with a hook -->
### Added
- something new

## [1.0.0] - 2026-01-01
### Added
- something old
EOF

if ! bash "$work/scripts/publish-release.test.sh" > "$work/base" 2>&1; then
    printf 'BASELINE FAILED - refusing to judge mutations\n'
    grep '^NOT OK' "$work/base" | head -5
    exit 1
fi
printf 'baseline: unmutated suite passes (%d assertions)\n\n' \
    "$(grep -c '^ok   - ' "$work/base")"

caught=0
weak=0
missed=0

mutate() { # name, sed-expr, expected assertion fragment
    local name=$1 expr=$2 expect=$3
    cp "$here/publish-release.sh" "$work/scripts/publish-release.sh"
    if ! sed -i.bak "$expr" "$work/scripts/publish-release.sh"; then
        printf 'BAD MUTATION  %-44s sed rejected the expression\n' "$name"
        missed=$((missed + 1))
        return
    fi
    # A sed expression that matches nothing "passes" by leaving the script intact,
    # so an unchanged file is a broken mutation, not a survived one.
    if cmp -s "$here/publish-release.sh" "$work/scripts/publish-release.sh"; then
        printf 'BAD MUTATION  %-44s sed matched no line\n' "$name"
        missed=$((missed + 1))
        return
    fi
    rm -f "$work/scripts/publish-release.sh.bak"

    if bash "$work/scripts/publish-release.test.sh" > "$work/out" 2>&1; then
        printf 'NOT CAUGHT  %-44s suite still passed\n' "$name"
        missed=$((missed + 1))
        return
    fi

    local why
    why=$(grep '^NOT OK' "$work/out" | sed 's/^NOT OK - //' | cut -d'(' -f1 | tr '\n' ';')
    # Bash substring test, not `printf | grep -q` - see publish-release.test.sh.
    if [ "${why#*"$expect"}" != "$why" ]; then
        printf 'caught      %-44s %s\n' "$name" "$expect"
        caught=$((caught + 1))
    else
        printf 'WEAK CATCH  %-44s failed [%s], expected [%s]\n' "$name" "$why" "$expect"
        weak=$((weak + 1))
    fi
}

# Each mutation names the assertion that has to catch it.

# 1. The ordering bug: publish without ever uploading, so the release is live with
#    no packages and the documented download 404s.
mutate "never upload the packages" \
    's|^gh release upload .*$|:|' \
    "draft, upload and publish all happened"

# 2. The Latest badge gets stolen by a release candidate.
mutate "mark every release as latest" \
    's|flags+=(--prerelease)|flags+=(--latest)|' \
    "prerelease is flagged"

# 3. Re-uploading fails because the asset already exists.
mutate "drop --clobber from the upload" \
    's| --clobber ||' \
    "uploads use --clobber"

# 4. A packaging step that produced nothing ships a release with no assets.
mutate "skip validating the assets exist" \
    's|^    \[ -f "\$f" \] .*|    :|' \
    "an unmatched asset glob fails"

# 5. The release stays a draft forever - the original v1.6.0 bug.
mutate "never publish" \
    's|^gh release edit "\$tag" "\${repo_args\[@\]}" --draft=false|:|' \
    "draft, upload and publish all happened"

# 6. A missing changelog entry has to stop the release. Swapping the extractor call
#    for a canned valid dump is the honest version of "ignore its failure": the job
#    then publishes a release assembled from nothing, exactly what a forgotten
#    CHANGELOG entry must never do.
mutate "ignore a failing notes extractor" \
    's|^dump=.*release-notes.sh.*--dump)$|printf -v dump "TITLE=fallback\\nsubstitute"|' \
    "no changelog entry stops the release"

# 7. The title is dropped, so releases silently read "vX.Y.Z".
mutate "drop the title from create" \
    's|--title "\$title" --notes "\$notes"|--notes "$notes"|' \
    "title comes from the marker"

# 8. The v prefix is trusted instead of normalised, so v1.6.0 makes vv1.6.0.
mutate 'trust the v prefix instead of normalising' \
    's|^tag="v\${raw#v}"|tag="$raw"|' \
    "creates the release as v2.0.0"

# 9. Existing releases are never detected, so human-authored notes get clobbered.
mutate "treat every release as new" \
    's|^if gh release view "\$tag" "\${repo_args\[@\]}" >/dev/null 2>&1; then|if false; then|' \
    "keeps human-authored notes"

printf '\n%d caught, %d weak, %d missed\n' "$caught" "$weak" "$missed"
[ "$missed" -eq 0 ] && [ "$weak" -eq 0 ]
