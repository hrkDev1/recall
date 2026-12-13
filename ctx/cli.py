import typer 
import os 
import sys
import json 
from pathlib import Path
from rich.console import Console
from rich.panel import Panel 
from ctx.config import config_path , load_config
from ctx.extractor import is_allowed_path , com_hash , extract_text , chunk_text
from ctx.storage import Storage
from ctx.engine import SearchEngine

app = typer.Typer(add_completion=False, no_args_is_help=True, help="Local file searching tool")
console = Console()

def process_paths(paths , cfg , store , engine):
    chunk_words = cfg["settings"]["chunk_words"]
    overlap_words = cfg["settings"]["overlap_words"]
    index_count = 0
    skip_count = 0 

    for raw_p in paths:
        p = raw_p.resolve()
        p_str = str(p)
        if not p.exists():
            store.remove_file(str(p))
            console.print(f"[yellow] - Removed: [/yellow] {str(p)}")
            continue

        if not is_allowed_path(p , cfg):
            skip_count += 1
            continue

        mtime = p.stat().st_mtime
        meta = store.get_file_meta(str(p))
        if meta is not None and meta[1] == mtime:
            skip_count +=1
            continue

        sha = com_hash(p)
        if meta is not None and meta[2] == sha:
            store.conn.execute("UPDATE files SET mtime = ? WHERE path = ?" , (mtime , str(p)))
            store.conn.commit()
            skip_count +=1
            continue

        text = extract_text(p)
        chunks = chunk_text(text , size=chunk_words , overlap=overlap_words)
        if len(chunks) == 0:
            store.remove_file(str(p))
            skip_count +=1
            continue

        vecs = engine.embed(chunks)
        store.upsert_file(str(p) , mtime , sha , chunks , vecs)
        index_count +=1
        console.print(f"[green]+ Indexed:[/green] {p_str} ({len(chunks)} chunks)")
    console.print(f"[dim]Done: {index_count} indexed, {skip_count} skipped.[/dim]")

@app.command()
def init():
    cfg = load_config()
    console.print(f"[cyan]Config ready at:[/cyan] {config_path}")
    engine = SearchEngine(cfg)
    engine.embed(["warmup"])
    console.print("[bold green]Model cached and ready.[/bold green]")


@app.command()
def config():
    load_config()
    typer.launch(str(config_path))


@app.command("index-files")
def index_files(paths: list[Path] = typer.Argument(..., help="Specific file paths to index or remove")):
    cfg = load_config()
    store = Storage()
    engine = SearchEngine(cfg)
    process_paths(paths  , cfg , store , engine )

@app.command()
def index(directory: Path = typer.Argument(..., exists=True, file_okay=False)):
    cfg = load_config()
    store = Storage()
    engine = SearchEngine(cfg)
    ignore_dir = cfg["ignore_dirs"]

    candidates = []
    for dirpath , dirnames , filenames in os.walk(directory.resolve()):
        kept_dirs = []
        for d in dirnames:
            if d not in ignore_dir and not d.startswith("."):
                kept_dirs.append(d)
        dirnames[:] = kept_dirs

        for fname in filenames:
            candidates.append(Path(dirpath) / fname )

    process_paths(candidates , cfg , store , engine )


def build_query_items(q, cfg, store, engine, top=5, open_rank=0):
    items = []
    q_lower = q.strip().lower()
    for raw_tool in cfg.get("tools", []):
        if "|" in raw_tool:
            parts = raw_tool.split("|", 1)
            label = parts[0].strip()
            cmd = parts[1].strip()
            if q_lower in label.lower():
                items.append({
                    "type": "tool",
                    "title": label,
                    "sub": cmd,
                    "path": "",
                    "exec": cmd,
                })

    if len(q_lower) > 0:
        cur = store.conn.execute("SELECT path FROM files")
        for row in cur.fetchall():
            fpath = row[0]
            fname = Path(fpath).name
            if q_lower in fname.lower():
                items.append({
                    "type": "file",
                    "title": fname,
                    "sub": fpath,
                    "path": fpath,
                    "exec": f'xdg-open "{fpath}"',
                })

    results = engine.query(q, store, top_k=max(top, open_rank))
    for res in results[:top]:
        snippet = res["text"].replace("\n", " ")
        if len(snippet) > 110:
            snippet = snippet[:110] + "..."
        items.append({
            "type": "note",
            "title": f"{Path(res['path']).name} (chunk {res['chunk_index']})",
            "sub": snippet,
            "path": res["path"],
            "exec": f'xdg-open "{res["path"]}"',
        })
    return items, results


@app.command()
def query(
    q: str = typer.Argument(..., help="Search query"),
    top: int = typer.Option(5, "--top", "-n"),
    open_rank: int = typer.Option(0, "--open", "-o"),
    as_json: bool = typer.Option(False, "--json", help="Output machine-readable JSON"),
):
    cfg = load_config()
    store = Storage()
    engine = SearchEngine(cfg)
    items, results = build_query_items(q, cfg, store, engine, top=top, open_rank=open_rank)

    if as_json:
        print(json.dumps(items))
        return

    if len(results) == 0:
        console.print("[yellow]No matches found.[/yellow]")
        return

    if open_rank > 0:
        if open_rank <= len(results):
            target = results[open_rank - 1]["path"]
            console.print(f"[cyan]Opening:[/cyan] {target}")
            typer.launch(target)
        return

    rank_num = 1
    for res in results[:top]:
        header = (
            f"[bold cyan]#{rank_num}[/bold cyan] {res['path']} "
            f"[dim](chunk {res['chunk_index']} | sem: {res['semantic_score']:.2f} | bm25: {res['bm25_score']:.2f})[/dim]"
        )
        console.print(Panel(res["text"], title=header, title_align="left", border_style="blue"))
        rank_num += 1


@app.command()
def serve():
    """Run a persistent JSON-lines query worker on stdin/stdout with a warm embedding model."""
    cfg = load_config()
    store = Storage()
    engine = SearchEngine(cfg)
    engine.get_model()
    print(json.dumps({"ready": True}), flush=True)

    for raw_line in sys.stdin:
        line = raw_line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
            q = str(req.get("q", ""))
            top = int(req.get("top", 6))
            items, _ = build_query_items(q, cfg, store, engine, top=top)
            print(json.dumps({"results": items}), flush=True)
        except Exception as exc:
            print(json.dumps({"results": [], "error": str(exc)}), flush=True)


@app.command()
def status():
    """Show index database and vector store statistics."""
    store = Storage()
    stats = store.get_stats()
    console.print(
        f"[cyan]Files:[/cyan] {stats['files']}  "
        f"[cyan]Chunks:[/cyan] {stats['chunks']}  "
        f"[cyan]Free slots:[/cyan] {stats['free_slots']}  "
        f"[cyan]DB:[/cyan] {stats['db_bytes'] / 1024:.1f} KB  "
        f"[cyan]Vectors:[/cyan] {stats['vector_bytes'] / 1024:.1f} KB"
    )


@app.command()
def remove(path: Path = typer.Argument(..., help="File path to remove from the index")):
    """Remove a specific file from the index."""
    store = Storage()
    resolved = str(path.resolve())
    store.remove_file(resolved)
    console.print(f"[yellow]Removed:[/yellow] {resolved}")


@app.command()
def clear(yes: bool = typer.Option(False, "--yes", "-y", help="Confirm clearing the entire index")):
    """Clear all indexed files, chunks, and vectors."""
    if not yes:
        typer.confirm("Clear the entire index?", abort=True)
    store = Storage()
    store.clear_all()
    console.print("[green]Index cleared.[/green]")


if __name__ == "__main__":
    app()
    
