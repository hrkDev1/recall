from pathlib import Path
import shutil

app_dir = Path(__file__).parent.parent
user_config_path = Path.home() / ".ctx" / "config.txt"
config_path = user_config_path if user_config_path.exists() else (app_dir / "config")
db_path = app_dir / "index.db"
vector_dir = app_dir / "vector"
dim = 384

default_config_source = Path(__file__).resolve().parent / "config.default.txt"

def load_config():
    app_dir.mkdir(parents=True, exist_ok=True)
    if not config_path.exists() and default_config_source.exists():
        shutil.copy2( default_config_source , config_path)

    cfg = {
        "watch": [],
        "include_ext": [],
        "exclude_ext": [],
        "ignore_dirs": [],
        "ignore_files": [],
        "tools": [],
        "settings": {
            "debounce_ms": 2000,
            "max_file_size_mb": 15,
            "chunk_words": 170,
            "overlap_words": 30,
            "model": "sentence-transformers/all-MiniLM-L6-v2",
            "threads": 2,
        },
    }

    if not config_path.exists():
        return cfg

    int_keys = {"debounce_ms", "max_file_size_mb", "chunk_words", "overlap_words", "threads", "multiplier"}
    section = None

    for raw_line in config_path.read_text(encoding="utf-8").splitlines():
        line = raw_line.split("#", 1)[0].strip()
        if not line:
            continue
        if line.startswith("[") and line.endswith("]"):
            section = line[1:-1].strip().lower()
            continue
        if section == "settings" and "=" in line:
            k, v = map(str.strip, line.split("=", 1))
            if k in int_keys:
                try:
                    cfg["settings"][k] = int(v)
                except ValueError:
                    pass
            else:
                cfg["settings"][k] = v
        elif section in cfg and isinstance(cfg[section], list):
            cfg[section].append(line)

    return cfg
    
