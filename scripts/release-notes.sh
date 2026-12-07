#!/usr/bin/env bash
#
# Extract a release's changelog section so the release workflow can publish a
# GitHub Release from CHANGELOG.md instead of leaving a draft with placeholder
# notes for a human.
#
# Why this exists: pushing a `v*` tag is supposed to ship a release, but the
# workflow could not author notes, so `packages` created a *draft* reading
# "Automated build. Replace these notes...". A draft is invisible to
# `releases/latest`, so v1.5.0 kept the Latest badge after v1.6.0 shipped and
# the documented install snippet
#
#   VER=$(curl .../releases/latest | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
#   curl -fsSLO ".../download/v${VER}/conman-server_${VER}_amd64.deb"
#
# kept handing users the previous version. The bug is only visible on the
# releases page, which nobody looks at on a green CI run.
#
# Usage:
#   release-notes.sh <version>            # print the markdown body for vX.Y.Z
#   release-notes.sh <version> --title    # print the release title
#   release-notes.sh <version> --dump     # print both, as TITLE=<...> / body
#
# Exits non-zero when the version has no CHANGELOG section. That is the point:
# an entry someone forgot to write must stop the release rather than ship a
# placeholder nobody will ever replace.
#
# Optional title hook. The changelog heading is Keep a Changelog format and the
# repo's release titles carry an editorial hook ("v1.6.0 - The dashboard says
# when it does not know yet"), which does not fit in that heading. Put an HTML
# comment on the line under the heading and it is used as the title and stripped
# from the body. It renders invisibly on GitHub, so the changelog still reads as
# if it were not there. Without it the title is just "vX.Y.Z".

set -euo pipefail

die() {
    printf 'release-notes: %s\n' "$1" >&2
    exit 1
}

repo_root() {
    local dir
    dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
    CDPATH= cd -- "$dir/.." && pwd
}

root=$(repo_root)
changelog="$root/CHANGELOG.md"
[ -f "$changelog" ] || die "no CHANGELOG.md at $changelog"

raw_version=${1:-}
[ -n "$raw_version" ] || die "usage: release-notes.sh <version> [--title|--dump]"
mode=${2:-body}

# Tags are vX.Y.Z, everything else in the toolchain (VERSION, build arg, package
# filenames) is bare. Accept either and normalise, rather than assuming how the
# operator typed it.
bare=${raw_version#v}
if ! printf '%s\n' "$bare" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$'; then
    die "expected a version like 1.6.0 or v1.6.0-rc1, got '$raw_version'"
fi

case "$mode" in
    body | --title | --dump) ;;
    *) die "unknown mode '$mode' (expected --title, --dump, or nothing)" ;;
esac

# Match by literal prefix rather than regex: index() avoids having to escape the
# dots in the version, which would otherwise match "1x6x0" quite happily.
start=$(awk -v hdr="## [$bare]" 'index($0, hdr) == 1 { print NR; exit }' "$changelog")
if [ -z "$start" ]; then
    die "CHANGELOG.md has no '## [$bare]' section - write the entry before releasing"
fi

# A changelog is ordered newest-first, but that is a convention, not a check.
# Refuse a section with no heading after it only when it is genuinely last; the
# file legitimately ends with the oldest entry.
end=$(awk -v s="$start" 'NR > s && /^## / { print NR; exit }' "$changelog")
[ -n "$end" ] || end=$(( $(wc -l < "$changelog") + 1 ))

# What counts as a marker line, shared by both extractors below. Passing it in as
# a variable keeps the title and the body from disagreeing about what a marker is -
# they must agree, or a line can be dropped from the notes while its title is
# ignored, silently losing content.
#
# It is anchored to the whole line (surrounding whitespace only) deliberately.
# Matching `<!-- release-title:` anywhere is a data-loss bug: a changelog bullet
# that merely *documents* this convention would be eaten as the title and deleted
# from the notes. That is not hypothetical - the [Unreleased] entry added with this
# change does exactly that, and the unanchored version really did drop the bullet.
marker_re='^[[:space:]]*<!-- release-title:[^>]*-->[[:space:]]*$'

title=$(awk -v s="$start" -v e="$end" -v re="$marker_re" '
    NR > s && NR < e && $0 ~ re {
        sub(/^[[:space:]]*<!-- release-title:[[:space:]]*/, "")
        sub(/[[:space:]]*-->[[:space:]]*$/, "")
        print
        exit
    }' "$changelog")
[ -n "$title" ] || title="v$bare"

# Body = everything under the heading up to the next one, minus the title
# marker (which is metadata for this script, not release prose), with leading
# and trailing blank lines removed so the notes do not start with padding.
body=$(awk -v s="$start" -v e="$end" -v re="$marker_re" '
    NR > s && NR < e {
        if ($0 ~ re) next
        print
    }' "$changelog" |
    awk '
        !started && NF == 0 { next }
        NF > 0 { have = NR }
        { lines[NR] = $0 }
        END {
            for (i = 1; i <= have; i++) if (i in lines) print lines[i]
        }')

if [ -z "$body" ]; then
    die "the '## [$bare]' section is empty - nothing to publish"
fi

case "$mode" in
    --title) printf '%s\n' "$title" ;;
    --dump)
        printf 'TITLE=%s\n' "$title"
        printf '%s\n' "$body"
        ;;
    body) printf '%s\n' "$body" ;;
esac
