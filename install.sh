#!/usr/bin/env bash
set -euo pipefail

REPO="hrkdev1/recall"

case "$(uname -m)" in
    x86_64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
    *)
        echo "Unsupported architecture: $(uname -m)" >&2
        exit 1
        ;;
esac

TMP_DIR=$(mktemp -d /tmp/recall-install.XXXXXX)
trap 'rm -rf "$TMP_DIR"' EXIT

ARCHIVE="$TMP_DIR/archive.tar.gz"
EXTRACT_DIR="$TMP_DIR/extracted"
mkdir -p "$EXTRACT_DIR"

if [ $# -ge 1 ] && [ -f "$1" ]; then
    echo "Using local archive $1..."
    cp "$1" "$ARCHIVE"
    TAG="${TAG:-$(basename "$1" .tar.gz)}"
else
    TAG=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" | grep '"tag_name":' | cut -d'"' -f4)
    if [ -z "$TAG" ]; then
        echo "Failed to resolve latest release tag from $REPO" >&2
        exit 1
    fi

    BUNDLE="recall-$TAG-linux-$ARCH.tar.gz"
    echo "Downloading recall $TAG (linux-$ARCH)..."
    if ! curl -fsSL "https://github.com/$REPO/releases/download/$TAG/$BUNDLE" -o "$ARCHIVE" 2>/dev/null; then
        echo "Release bundle not found; falling back to tag archive $TAG.tar.gz..."
        curl -fsSL "https://github.com/$REPO/archive/refs/tags/$TAG.tar.gz" -o "$ARCHIVE"
    fi
fi

tar -xzf "$ARCHIVE" -C "$EXTRACT_DIR"

if [ -f "$EXTRACT_DIR/ctx-daemon" ]; then
    ROOT="$EXTRACT_DIR"
    DAEMON_BIN="$ROOT/ctx-daemon"
    TUI_BIN="$ROOT/ctx-tui"
    CONFIG_DEFAULT="$ROOT/config.default.txt"
    QUICKSHELL_DIR="$ROOT/quickshell"
else
    ROOT=$(find "$EXTRACT_DIR" -mindepth 1 -maxdepth 1 -type d | head -n1)
    if [ -z "$ROOT" ]; then
        echo "Unexpected archive layout" >&2
        exit 1
    fi
    DAEMON_BIN="$ROOT/daemon/ctx-daemon"
    TUI_BIN="$ROOT/ui/tui/ctx-tui"
    CONFIG_DEFAULT="$ROOT/config.default.txt"
    QUICKSHELL_DIR="$ROOT/ui/quickshell"

    if [ ! -x "$DAEMON_BIN" ] && command -v go &> /dev/null; then
        (cd "$ROOT/daemon" && go build -o ctx-daemon .)
    fi
    if [ ! -x "$TUI_BIN" ] && command -v go &> /dev/null; then
        (cd "$ROOT/ui/tui" && go build -o ctx-tui .)
    fi
fi

mkdir -p ~/.local/bin
install -m 755 "$DAEMON_BIN" ~/.local/bin/ctx-daemon
install -m 755 "$TUI_BIN" ~/.local/bin/ctx-tui

mkdir -p ~/.ctx
if [ ! -f ~/.ctx/config.txt ]; then
    cp "$CONFIG_DEFAULT" ~/.ctx/config.txt
fi

# Install Python backend (ctx-search) into a dedicated venv
VENV_DIR="$HOME/.local/share/recall/venv"
if command -v python3 &> /dev/null; then
    python3 -m venv "$VENV_DIR"
    "$VENV_DIR/bin/pip" install --quiet --upgrade pip
    if [ -d "$ROOT/ctx" ]; then
        if ! "$VENV_DIR/bin/pip" install --quiet "$ROOT" 2>/dev/null; then
            "$VENV_DIR/bin/pip" install --quiet -r "$ROOT/ctx/requirements.txt"
            SITE_PACKAGES=$("$VENV_DIR/bin/python" -c 'import site; print(site.getsitepackages()[0])')
            rm -rf "$SITE_PACKAGES/ctx"
            cp -r "$ROOT/ctx" "$SITE_PACKAGES/ctx"
        fi
    else
        "$VENV_DIR/bin/pip" install --quiet "git+https://github.com/$REPO.git@$TAG"
    fi
    cat <<EOF > ~/.local/bin/ctx
#!/usr/bin/env bash
exec "$VENV_DIR/bin/python" -m ctx.cli "\$@"
EOF
    chmod +x ~/.local/bin/ctx
    echo "Warming up embedding model..."
    "$VENV_DIR/bin/python" -m ctx.cli init || true
else
    echo "Warning: python3 not found; semantic search requires Python 3.11+." >&2
fi

mkdir -p ~/.config/systemd/user
cat <<EOF > ~/.config/systemd/user/ctx-daemon.service
[Unit]
Description=Recall Semantic Search & Launcher Daemon
After=graphical-session.target

[Service]
Environment="PATH=%h/.local/share/recall/venv/bin:%h/.local/bin:/usr/local/bin:/usr/bin"
ExecStart=%h/.local/bin/ctx-daemon
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
EOF

systemctl --user daemon-reload
systemctl --user enable --now ctx-daemon.service

if command -v quickshell &> /dev/null; then
    read -r -p "quickshell found! add recall to quickshell? (y/n): " ans < /dev/tty || ans="n"
    if [ "$ans" = "y" ] || [ "$ans" = "Y" ]; then
        mkdir -p ~/.config/quickshell/recall
        cp -r "$QUICKSHELL_DIR/"* ~/.config/quickshell/recall/
        echo "done! run it with: quickshell -c recall"
    fi
fi

echo "All done! Make sure ~/.local/bin is in your PATH."
