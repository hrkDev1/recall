# Recall (`ctx`)

A fast local semantic filee search engine, `desktop` application launcher , and system utility runner for linux, Powered by a go daemon , hybrid SQLITE FTS5 + vector search , a bubbletea tui and a quick shell overlay 

## Screenshots

### Instant App & Command Launcher
Browsing installed `.desktop` applications with metadata preview (`Desktop ID`, `Categories`, `Exec`, and running state):

![Instant App Launcher](assets/tui-instant-apps.png)

### Semantic Document Search
Hybrid FTS5 + vector search across indexed PDFs and documents (even with typos like `stratergies`), showing matched passages in the preview pane:

![Semantic Document Search](assets/tui-semantic-search.png)

## Features

**Hyprid search**: combines sqlite fts5 exact keyword maching with dense vector embeddings (`all-MiniLM-L6-v2`) using RRF

**Persistent Query worker**: ctx-daemon keeps a warm python worker alive for law-latency semetic search and watches configured dir via kernel notification `fsnotify`

**App Launcher**: scans `.desktop` entres , respect `terminal=true` and tryExeec , launches gui apps with gio_launche , and open all the files based on the default set in the system.

**Two Frontends**: it contain tui and a cli based clients to run the app and also you can integrate it in the normal quickshell too through changing the qml file with the given one . 

**Commands runner**: it can run a command directly without requiring you to run the terminal for some short quick commands that allow faster workflow , so you can directly copy the required info or run a background command like server or proxy without needing to open a terminal for full time.

**Cliphipy Intigration**: also the clipboard history was also added , so you can directly search it too, currently its not supporting images but maybe in future.

## Quick Install (Prebuilt Binaries)

Download the latest release binaries (`ctx-daemon`, `ctx-tui`), set up the default config, and enable the `systemd` user daemon:

```bash
curl -fsSL https://raw.githubusercontent.com/hrkDev1/recall/refs/heads/main/install.sh | bash
```

> **Note (`full` branch):** I have added more features and stabilized the full launcher, though it was AI-assisted. If you want to test that version, check out the [`full`](https://github.com/hrkDev1/recall/tree/full) branch.

To download and build from the `full` branch only:

```bash
git clone --branch full --single-branch --depth 1 https://github.com/hrkDev1/recall.git recall-full
cd recall-full

python -m venv ctx/venv
ctx/venv/bin/pip install -e .

mkdir -p ~/.ctx
cp -n config.default.txt ~/.ctx/config.txt

(cd daemon && go build -o ctx-daemon .)
(cd ui/tui && go build -o ctx-tui .)

mkdir -p ~/.local/bin
install -m 755 daemon/ctx-daemon ~/.local/bin/ctx-daemon
install -m 755 ui/tui/ctx-tui ~/.local/bin/ctx-tui
```

## Requirements

- Linux (wayland )
- python 
- go 
- xdg-utils

## Build & setup 


```bash
git clone https://github.com/hrkdev1/recall.git
cd recall

# 1. Python backend
python -m venv ctx/venv
ctx/venv/bin/pip install -e .

# 2. Config
mkdir -p ~/.ctx
cp config.default.txt ~/.ctx/config.txt

# 3. Build Go binaries
cd daemon && go build -o ctx-daemon . && cd ..
cd ui/tui && go build -o ctx-tui . && cd ..

# 4. Install binaries
mkdir -p ~/.local/bin
install -m 755 daemon/ctx-daemon ~/.local/bin/ctx-daemon
install -m 755 ui/tui/ctx-tui ~/.local/bin/ctx-tui
```

Warm up the embedding model once:

```bash
ctx/venv/bin/python -m ctx.cli init
```

## Usage

- **TUI Launcher**: Run `ctx-tui` (or bind it to a hotkey in your compositor inside a floating terminal).
  - `↑` / `↓` (or `Ctrl+P` / `Ctrl+N`): Navigate
  - `Tab` / `Shift+Tab`: Switch category (`All`, `Apps`, `Commands`, `Files`, `Docs`)
  - `Enter`: Launch app / open file / run command
  - `Ctrl+Y`: Copy path or command
  - `Ctrl+O`: Open containing folder
  - `Ctrl+C`: Clear query (or quit when empty)
  - `Esc`: Quit
- **Quickshell Overlay**: Copy `ui/quickshell/` to `~/.config/quickshell/recall/` and run `quickshell -c recall`.
- **CLI**:
  - `ctx index <dir>` — index a directory
  - `ctx query "<text>"` — search from the terminal (`--json` for JSON output, `--open <rank>` to open)
  - `ctx status` — show indexed file/chunk counts and DB/vector sizes
  - `ctx remove <path>` / `ctx clear` — remove a file or reset the index

## License

MIT — see [LICENSE](LICENSE).
