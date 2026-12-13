#!/usr/bin/env bash
set -e

# Where the repo is cloned
PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_DIR="$HOME/.local/bin"
CONFIG_DIR="$HOME/.ctx"
SERVICE_DIR="$HOME/.config/systemd/user"

echo "=== Installing ctx ==="

# 1. Check if python3 and go exist
if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 is not installed. Please install python3 first."
    exit 1
fi

if ! command -v go >/dev/null 2>&1; then
    echo "Error: go is not installed. Please install golang first."
    exit 1
fi

# 2. Setup Python virtual environment and install packages
echo "[1/5] Setting up Python environment..."
cd "$PROJECT_DIR"
python3 -m venv .venv
source .venv/bin/activate
pip install --upgrade pip
pip install typer rich fastembed numpy onnxruntime pypdf

# 3. Create ~/.ctx folder and default config.txt if missing
echo "[2/5] Creating config directory..."
mkdir -p "$CONFIG_DIR"
if [ ! -f "$CONFIG_DIR/config.txt" ]; then
    cat << EOF > "$CONFIG_DIR/config.txt"
[watch]
$HOME/Documents
$HOME/Notes

[exclude_ext]
.png
.jpg
.mp4
.zip

[ignore_dirs]
.git
node_modules
__pycache__
.venv
venv

[ignore_files]

[tools]
Power: Shutdown | systemctl poweroff
Power: Reboot | systemctl reboot
Power: Suspend | systemctl suspend
Power: Lock Screen | loginctl lock-session

[settings]
debounce_ms = 2000
max_file_size_mb = 15
chunk_words = 170
overlap_words = 30
model = Xenova/all-MiniLM-L6-v2
threads = 2
EOF
    echo "Created default config at $CONFIG_DIR/config.txt"
fi

# 4. Build Go binaries (ctx-daemon and ctx-tui)
echo "[3/5] Building Go daemon and TUI..."
mkdir -p "$INSTALL_DIR"

cd "$PROJECT_DIR/daemon"
go mod tidy
go build -o "$INSTALL_DIR/ctx-daemon" .

cd "$PROJECT_DIR/ui/tui"
go mod tidy
go build -o "$INSTALL_DIR/ctx-tui" .

# Also create a small wrapper script for the python CLI
cat << EOF > "$INSTALL_DIR/ctx"
#!/usr/bin/env bash
cd "$PROJECT_DIR"
"$PROJECT_DIR/.venv/bin/python" -m ctx.cli "\$@"
EOF
chmod +x "$INSTALL_DIR/ctx"

# 5. Setup systemd user service for ctx-daemon
echo "[4/5] Setting up background daemon service..."
mkdir -p "$SERVICE_DIR"
cat << EOF > "$SERVICE_DIR/ctx-daemon.service"
[Unit]
Description=ctx Local Semantic Search & Watcher Daemon
After=graphical-session.target

[Service]
ExecStart=$INSTALL_DIR/ctx-daemon
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
EOF

systemctl --user daemon-reload
systemctl --user enable --now ctx-daemon

# 6. Run initial index
echo "[5/5] Running first index..."
"$INSTALL_DIR/ctx" index "$HOME/Documents" 2>/dev/null || true

echo ""
echo "=== Done! ==="
echo "Make sure $INSTALL_DIR is in your PATH."
echo "Commands available:"
echo "  ctx-tui          -> Open terminal launcher"
echo "  ctx query '...'  -> Search from CLI"
echo "  quickshell -p $PROJECT_DIR/ui/quickshell/shell.qml -> Open GUI overlay"