import sqlite3
import numpy as np
from ctx.config import app_dir , db_path, vector_dir, dim


class Storage:
    def __init__(self):
        if not app_dir.exists():
            app_dir.mkdir(parents=True)
        self.conn = sqlite3.connect(db_path, timeout=5.0)
        self.conn.execute("PRAGMA busy_timeout=3000;")
        self.conn.execute("PRAGMA journal_mode=WAL;")
        self.conn.execute("PRAGMA foreign_keys=ON;")
        self.init_schema()

    def init_schema(self):
        self.conn.executescript("""
            CREATE TABLE IF NOT EXISTS files (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                path TEXT UNIQUE NOT NULL,
                mtime REAL NOT NULL,
                sha256 TEXT NOT NULL
            );
            CREATE TABLE IF NOT EXISTS chunks (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                file_id INTEGER NOT NULL,
                chunk_index INTEGER NOT NULL,
                vector_row INTEGER UNIQUE NOT NULL,
                text TEXT NOT NULL,
                FOREIGN KEY(file_id) REFERENCES files(id) ON DELETE CASCADE
            );
            CREATE TABLE IF NOT EXISTS free_slots (
                vector_row INTEGER PRIMARY KEY
            );
            CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
                text,
                content='chunks',
                content_rowid='id'
            );
            CREATE TRIGGER IF NOT EXISTS chunks_ai AFTER INSERT ON chunks BEGIN
                INSERT INTO chunks_fts(rowid, text) VALUES (new.id, new.text);
            END;
            CREATE TRIGGER IF NOT EXISTS chunks_ad AFTER DELETE ON chunks BEGIN
                INSERT INTO chunks_fts(chunks_fts, rowid, text) VALUES('delete', old.id, old.text);
            END;
        """)
        self.conn.commit()

    def get_file_meta(self, path):
        cur = self.conn.execute("SELECT id, mtime, sha256 FROM files WHERE path = ?", (path,))
        return cur.fetchone()

    def remove_file(self, path):
        cur = self.conn.execute("SELECT id FROM files WHERE path = ?", (path,))
        row = cur.fetchone()
        if row is None:
            return

        file_id = row[0]
        slots = self.conn.execute("SELECT vector_row FROM chunks WHERE file_id = ?", (file_id,)).fetchall()
        for slot in slots:
            self.conn.execute("INSERT OR IGNORE INTO free_slots(vector_row) VALUES (?)", (slot[0],))

        self.conn.execute("DELETE FROM files WHERE id = ?", (file_id,))
        self.conn.commit()

    def allocate_rows(self, count):
        rows = self.conn.execute(
            "SELECT vector_row FROM free_slots ORDER BY vector_row ASC LIMIT ?", (count,)
        ).fetchall()

        free = []
        for r in rows:
            free.append(r[0])
            self.conn.execute("DELETE FROM free_slots WHERE vector_row = ?", (r[0],))

        row_bytes = dim * 4
        if vector_dir.exists():
            current_rows = vector_dir.stat().st_size // row_bytes
        else:
            current_rows = 0

        needed = count - len(free)
        target_rows = list(free)

        i = 0
        while i < needed:
            target_rows.append(current_rows + i)
            i += 1

        total_rows = current_rows + needed
        return target_rows, total_rows

    def upsert_file(self, path, mtime, sha256, chunks, vectors):
        self.remove_file(path)
        target_rows, total_rows = self.allocate_rows(len(chunks))

        if vector_dir.exists():
            mode = "r+"
        else:
            mode = "w+"

        mm = np.memmap(vector_dir, dtype=np.float32, mode=mode, shape=(total_rows, dim))
        i = 0
        while i < len(target_rows):
            row_id = target_rows[i]
            mm[row_id] = vectors[i]
            i += 1
        mm.flush()
        del mm

        cur = self.conn.execute(
            "INSERT INTO files (path, mtime, sha256) VALUES (?, ?, ?)", (path, mtime, sha256)
        )
        file_id = cur.lastrowid

        i = 0
        while i < len(chunks):
            self.conn.execute(
                "INSERT INTO chunks (file_id, chunk_index, vector_row, text) VALUES (?, ?, ?, ?)",
                (file_id, i, target_rows[i], chunks[i]),
            )
            i += 1

        self.conn.commit()

    def search_fts(self, query, limit=100):
        clean_query = query.replace('"', "")
        raw_words = clean_query.split()
        tokens = []
        for w in raw_words:
            safe_word = clean_token(w)
            if safe_word:
                tokens.append('"' + safe_word + '"')

        if len(tokens) == 0:
            return {}

        fts_query = " OR ".join(tokens)
        try:
            cur = self.conn.execute("""
                SELECT c.vector_row, -bm25(chunks_fts) AS score
                FROM chunks_fts
                JOIN chunks c ON chunks_fts.rowid = c.id
                WHERE chunks_fts MATCH ?
                ORDER BY score DESC
                LIMIT ?
            """, (fts_query, limit))

            results = {}
            for row in cur.fetchall():
                results[row[0]] = float(row[1])
            return results
        except sqlite3.OperationalError:
            return {}

    def get_active_rows(self):
        cur = self.conn.execute("""
            SELECT c.vector_row, f.path, c.chunk_index, c.text
            FROM chunks c
            JOIN files f ON c.file_id = f.id
        """)
        return cur.fetchall()

    def get_stats(self):
        files_count = self.conn.execute("SELECT COUNT(*) FROM files").fetchone()[0]
        chunks_count = self.conn.execute("SELECT COUNT(*) FROM chunks").fetchone()[0]
        free_count = self.conn.execute("SELECT COUNT(*) FROM free_slots").fetchone()[0]
        return {
            "files": files_count,
            "chunks": chunks_count,
            "free_slots": free_count,
            "db_bytes": db_path.stat().st_size if db_path.exists() else 0,
            "vector_bytes": vector_dir.stat().st_size if vector_dir.exists() else 0,
        }

    def clear_all(self):
        self.conn.executescript("""
            DELETE FROM chunks;
            DELETE FROM files;
            DELETE FROM free_slots;
        """)
        self.conn.commit()
        if vector_dir.exists():
            vector_dir.unlink()



def clean_token(word):
    safe_word = ""
    for ch in word:
        if ch.isalnum() or ch == "_" or ch == "-":
            safe_word += ch
    return safe_word
    