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

TAG=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" | grep '"tag_name":' | cut -d'"' -f4)
if [ -z "$TAG" ]; then
    echo "Failed to resolve latest release tag from $REPO" >&2
    exit 1
fi

echo "Downloading recall $TAG (linux-$ARCH)..."
TMP_DIR=$(mktemp -d /tmp/recall-install.XXXXXX)
trap 'rm -rf "$TMP_DIR"' EXIT

BUNDLE="recall-$TAG-linux-$ARCH.tar.gz"
curl -fsSL "https://github.com/hrkdev1/recall/releases/download/$TAG/$BUNDLE" -o "$TMP_DIR/$BUNDLE"
tar -xzf "$TMP_DIR/$BUNDLE" -C "$TMP_DIR"

mkdir -p ~/.local/bin
install -m 755 "$TMP_DIR/ctx-daemon" ~/.local/bin/ctx-daemon
install -m 755 "$TMP_DIR/ctx-tui" ~/.local/bin/ctx-tui

mkdir -p ~/.ctx
if [ ! -f ~/.ctx/config.txt ]; then
    cp "$TMP_DIR/config.default.txt" ~/.ctx/config.txt
fi

# Install Python backend (ctx-search) into a dedicated venv
VENV_DIR="$HOME/.local/share/recall/venv"
if command -v python3 &> /dev/null; then
    python3 -m venv "$VENV_DIR"
    "$VENV_DIR/bin/pip" install --quiet --upgrade pip
    "$VENV_DIR/bin/pip" install --quiet "git+https://github.com/$REPO.git@$TAG"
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
        cp -r "$TMP_DIR/quickshell/"* ~/.config/quickshell/recall/
        echo "done! run it with: quickshell -c recall"
    fi
fi

echo "All done! Make sure ~/.local/bin is in your PATH."