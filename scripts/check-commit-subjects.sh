#!/usr/bin/env bash
# Reads commit subjects from standard input, one per line, and fails if any
# does not follow Conventional Commits. It must run on macOS's Bash 3.2.
set -euo pipefail

types='build|chore|ci|docs|feat|fix|perf|refactor|revert|style|test'
pattern="^($types)(\([a-z0-9][a-z0-9._/-]*\))?!?: [^ ]"

count=0
invalid=0
while IFS= read -r subject || [[ -n "$subject" ]]; do
    count=$((count + 1))
    if ! [[ "$subject" =~ $pattern ]]; then
        printf 'not a Conventional Commit: %s\n' "$subject" >&2
        invalid=1
    fi
done

if ((count == 0)); then
    echo 'no commit subjects to check' >&2
    exit 1
fi
if ((invalid)); then
    echo "expected: type(scope): subject, where type is one of ${types//|/, }" >&2
    exit 1
fi
