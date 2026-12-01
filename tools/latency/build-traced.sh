#!/bin/sh
# Builds this checkout with two measurement hooks compiled in: a profile that
# SIGUSR1 starts and SIGUSR2 stops, and one trace line per Update. The hooks
# come in through go build -overlay, so nothing is written to the checkout
# and an ordinary build never contains them. Quote numbers from an ordinary
# binary; use this one to see where the time goes.
set -eu

if [ "$#" -ne 1 ]; then
    printf 'usage: %s <output-binary>\n' "$0" >&2
    exit 2
fi
here=$(CDPATH='' cd "$(dirname "$0")" && pwd)
repo_root=$(CDPATH='' cd "$here/../.." && pwd)
# Resolved from where the caller stands, without entering the directory: one
# that does not exist yet has no path to print, and go build makes it.
case $1 in
    /*) output=$1 ;;
    *) output=$PWD/$1 ;;
esac
generated=$(mktemp -d /tmp/am-traced.XXXXXX)
trap 'rm -rf "$generated"' EXIT
cd "$repo_root"
sed 's/^func (m \*Model) prepareFrame() {$/func (m *Model) prepareFrameInner() {/' internal/ui/frame_adapter.go > "$generated/frame_adapter.go"
sed 's/^func (m \*Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {$/func (m *Model) updateInner(msg tea.Msg) (tea.Model, tea.Cmd) {/' internal/ui/updates.go > "$generated/updates.go"
if ! grep -q prepareFrameInner "$generated/frame_adapter.go" || ! grep -q updateInner "$generated/updates.go"; then
    printf 'Model.Update or Model.prepareFrame is no longer declared where tools/latency/build-traced.sh renames it\n' >&2
    exit 1
fi
# Written by a JSON encoder: a checkout path may hold a quote or a backslash.
python3 - "$repo_root" "$here" "$generated" > "$generated/overlay.json" <<'PY'
import json
import sys

repo_root, here, generated = sys.argv[1:]
json.dump({"Replace": {
    f"{repo_root}/latency_profile_hook.go": f"{here}/hooks/profile.go.in",
    f"{repo_root}/internal/ui/latency_trace_hook.go": f"{here}/hooks/trace.go.in",
    f"{repo_root}/internal/ui/frame_adapter.go": f"{generated}/frame_adapter.go",
    f"{repo_root}/internal/ui/updates.go": f"{generated}/updates.go",
}}, sys.stdout)
PY
version=$(git describe --tags --always --dirty --long 2>/dev/null || echo dev)
go build -overlay "$generated/overlay.json" -o "$output" -ldflags "-X main.version=$version" .
printf 'Traced binary: %s (%s)\n' "$output" "$version"
