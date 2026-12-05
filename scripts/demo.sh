#!/usr/bin/env sh
# Creates a throwaway workspace to try gummi in: a directory with a couple
# of files (a git repository too when git is installed, for the sessions'
# own agents to commit in). gummi creates its .gummi directory lazily on
# first launch. Usage: scripts/demo.sh [dir]
set -eu

dir="${1:-$(mktemp -d "${TMPDIR:-/tmp}/gummi-demo.XXXXXX")}"
bin="$(cd "$(dirname "$0")/.." && pwd)/bin/gummi"

if [ ! -x "$bin" ]; then
    echo "bin/gummi not built — run 'make build' first" >&2
    exit 1
fi

mkdir -p "$dir"
cd "$dir"
if [ -z "$(ls -A .)" ]; then
    printf '# demo\n\nA playground for gummi.\n' > README.md
    printf 'package demo\n' > demo.go
    if command -v git >/dev/null 2>&1; then
        git init -q -b main .
        git config user.name >/dev/null 2>&1 || git config user.name "gummi demo"
        git config user.email >/dev/null 2>&1 || git config user.email "demo@example.invalid"
        git add .
        git commit -qm "initial"
    fi
fi
# a directory that already holds files is left exactly as it is

# .gummi is created lazily on first launch — no init step needed.
echo
echo "workspace ready: $dir"
echo "open it with:"
echo "  cd $dir && $bin"
