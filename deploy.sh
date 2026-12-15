#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "Building ctx-daemon..."
(cd "$ROOT_DIR/daemon" && go build -o ctx-daemon .)

echo "Building ctx-tui..."
(cd "$ROOT_DIR/ui/tui" && go build -o ctx-tui .)

mkdir -p "$HOME/.local/bin"
install -m 755 "$ROOT_DIR/daemon/ctx-daemon" "$HOME/.local/bin/ctx-daemon"
install -m 755 "$ROOT_DIR/ui/tui/ctx-tui" "$HOME/.local/bin/ctx-tui"


if systemctl --user list-unit-files ctx-daemon.service &>/dev/null; then
    echo "Restarting ctx-daemon.service..."
    systemctl --user restart ctx-daemon.service
    systemctl --user --no-pager -n 5 status ctx-daemon.service || true
fi

echo "Deployed ctx-daemon and ctx-tui to $HOME/.local/bin"

