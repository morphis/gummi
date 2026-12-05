#!/usr/bin/env bash
# Compares gummi web with an approved HTML mockup: seeds a workspace that
# resembles it, asserts what is drawn is there (and what was removed is not),
# and writes side-by-side pictures into <mockup>/parity/<new version>/.
#
#   GUMMI_PARITY_MOCKUP=/path/to/mockup scripts/web-parity.sh
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
suite="$root/e2e/web"
: "${GUMMI_PARITY_MOCKUP:?set GUMMI_PARITY_MOCKUP to the mockup directory (index.html, mobile.html)}"
if [ -f "$HOME/.local/pwlibs/env.sh" ]; then
    # shellcheck disable=SC1091
    . "$HOME/.local/pwlibs/env.sh"
fi
[ -x /usr/local/go/bin/go ] && PATH="/usr/local/go/bin:$PATH"
unset GUMMI_SPAWNED
while IFS= read -r v; do unset "$v"; done < <(env | sed -n 's/^\(GIT_CONFIG_[A-Z_0-9]*\)=.*/\1/p')
n=1
while [ -e "$GUMMI_PARITY_MOCKUP/parity/v$n" ]; do n=$((n + 1)); done
export GUMMI_PARITY_OUT="$GUMMI_PARITY_MOCKUP/parity/v$n"
mkdir -p "$GUMMI_PARITY_OUT"
cd "$suite"
if [ ! -d node_modules ] || [ package-lock.json -nt node_modules/.package-lock.json ]; then
    npm ci --no-audit --no-fund >/dev/null
fi
npx playwright install chromium-headless-shell >/dev/null
status=0
npx playwright test -c parity.config.ts "$@" || status=$?
echo "pictures: $GUMMI_PARITY_OUT"
exit $status
