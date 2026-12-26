#!/bin/sh
# Run from the repository root. Set BROWSER to a Chrome or Chromium executable.
set -eu
umask 077
if [ -z "${BROWSER:-}" ]; then
    for candidate in chromium chromium-browser google-chrome google-chrome-stable; do
        if command -v "$candidate" >/dev/null 2>&1; then
            BROWSER=$candidate
            break
        fi
    done
fi
if [ -z "${BROWSER:-}" ]; then
    echo 'Chrome or Chromium is required for the UI tests.' >&2
    exit 1
fi

work=$(mktemp -d /tmp/svcpool-ui.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
trap 'exit 1' INT TERM HUP
python3 tests/testui.py > "$work/page.html"
if ! "$BROWSER" --headless --user-data-dir="$work/profile" \
    --disable-background-networking --disable-component-update --disable-sync \
    --no-first-run --disable-gpu --window-size=1640,1210 --virtual-time-budget=2000 \
    --dump-dom "file://$work/page.html" > "$work/dom.html" 2>"$work/browser.log"; then
    echo 'Headless browser failed to start or complete the test.' >&2
    exit 1
fi
if ! grep -q '<body data-test="ok"' "$work/dom.html"; then
    echo 'UI regression failed.' >&2
    grep -oE 'data-fail="[a-z]+"' "$work/dom.html" >&2 || :
    exit 1
fi
echo 'UI regression passed.'
