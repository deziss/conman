#!/usr/bin/env bash
#
# Publish (or repair) the GitHub Release for a version, taking the title and
# body from CHANGELOG.md. Called by .github/workflows/release.yml.
#
# Why this is a script rather than YAML: releasing is the one job whose failure
# is invisible. A draft with placeholder notes still shows a green checkmark, and
# `releases/latest` - which INSTALLATION.md's install snippet depends on - keeps
# answering with the *previous* version. That is how v1.5.0 stayed "Latest" after
# v1.6.0 shipped. Anything that can silently no-op belongs where a test can poke
# it, so the whole flow lives here and `publish-release.test.sh` drives it with a
# stub `gh`.
#
# Usage:
#   publish-release.sh <version> [asset ...]
#
#   <version>       1.6.0 or v1.6.0; the release/tag is always vX.Y.Z
#   [asset ...]     files to attach; defaults to dist/*.deb dist/*.rpm
#                   dist/*-windows-amd64.zip
#
# Environment:
#   GITHUB_REPOSITORY  owner/repo (required; `gh` would infer it from a git
#                      checkout, but the tests must not depend on being in one)
#   GH_TOKEN           what `gh` authenticates with
#
# Policy, deliberately:
#   * Notes come from CHANGELOG.md. No entry -> release-notes.sh exits non-zero
#     and this stops. A forgotten entry blocks the release instead of shipping a
#     placeholder nobody replaces.
#   * Existing notes are never overwritten. On a re-run or workflow_dispatch
#     republish, a body that is neither empty nor the old placeholder text is
#     treated as human-authored.
#   * Assets are attached while the release is still a draft, and publishing is
#     the last command. A build that fails partway leaves a draft, never a live
#     release whose documented `dpkg -i` URL 404s.

set -euo pipefail

die() {
    printf 'publish-release: %s\n' "$1" >&2
    exit 1
}

repo_root() {
    local dir
    dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
    CDPATH= cd -- "$dir/.." && pwd
}

root=$(repo_root)
command -v gh >/dev/null 2>&1 || die "gh is not on PATH"
[ -n "${GITHUB_REPOSITORY:-}" ] || die "GITHUB_REPOSITORY must be set"

raw=${1:-}
[ -n "$raw" ] || die "usage: publish-release.sh <version> [asset ...]"
shift
tag="v${raw#v}"
version="${tag#v}"

# Assets are resolved before anything is written, so a packaging step that
# produced nothing fails here rather than after a release has gone live.
assets=("$@")
if [ ${#assets[@]} -eq 0 ]; then
    for f in "$root"/dist/*.deb "$root"/dist/*.rpm "$root"/dist/*-windows-amd64.zip; do
        [ -e "$f" ] && assets+=("$f")
    done
fi
[ ${#assets[@]} -gt 0 ] || die "no packages to attach (expected dist/*.deb, dist/*.rpm or dist/*-windows-amd64.zip)"
for f in "${assets[@]}"; do
    [ -f "$f" ] || die "asset '$f' does not exist"
done

# Subshell rather than a pipeline: under `pipefail` a pipeline into something
# that exits early (head, grep -q) kills the writer with SIGPIPE and the step
# exits 141 while having done everything right. With the 1.6.0 entry (85 KB)
# `printf '%s\n' "$dump" | head -n 1` returns 141, which under `-e` aborts the
# release. Parameter expansion has no pipeline, so it cannot fail that way.
dump=$(bash "$root/scripts/release-notes.sh" "$version" --dump)
first=${dump%%$'\n'*}
notes=${dump#*$'\n'}
title=${first#TITLE=}
[ "$first" != "$dump" ] || die "unexpected --dump output: no body lines"
[ -n "$title" ] || die "empty release title"
# There is deliberately no `[ -n "$notes" ]` check. Command substitution strips
# trailing newlines, so a dump containing a newline is guaranteed to have a
# non-whitespace byte after it - an "empty notes" state cannot be constructed.
# Writing the check anyway would ship a branch no test can enter, which is worse
# than no check: it looks like coverage while being unreachable. The two guards
# above are both reachable and both tested, via a stubbed extractor.

# A prerelease must not take the Latest badge, or the documented install snippet
# starts serving release candidates to everyone.
flags=()
case "$version" in
    *-*) flags+=(--prerelease) ;;
    *) flags+=(--latest) ;;
esac

repo_args=(--repo "$GITHUB_REPOSITORY")

if gh release view "$tag" "${repo_args[@]}" >/dev/null 2>&1; then
    existing=$(gh release view "$tag" "${repo_args[@]}" --json body --jq .body)
    case "$existing" in
        "" | *"Replace these notes"*)
            printf 'writing notes for %s from CHANGELOG.md\n' "$tag"
            gh release edit "$tag" "${repo_args[@]}" \
                --title "$title" --notes "$notes" "${flags[@]}"
            ;;
        *)
            printf 'release %s already has notes; leaving them as authored\n' "$tag"
            ;;
    esac
else
    # Draft even though the notes are final: the packages go on next.
    printf 'creating release %s with notes from CHANGELOG.md\n' "$tag"
    gh release create "$tag" "${repo_args[@]}" --draft \
        --title "$title" --notes "$notes" "${flags[@]}"
fi

gh release upload "$tag" "${assets[@]}" --clobber "${repo_args[@]}"

# Last, by construction: everything above can only ever leave a draft.
gh release edit "$tag" "${repo_args[@]}" --draft=false
printf 'published %s (%s, %d asset%s)\n' "$tag" "$title" "${#assets[@]}" \
    "$([ ${#assets[@]} -eq 1 ] && printf '' || printf 's')"
