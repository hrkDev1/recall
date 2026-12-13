import fnmatch
import hashlib
from pathlib import Path 
import pymupdf
import docx

binary_sig = {
    b"\x7fELF",
    b"MZ",
    b"\xfe\xed\xfa\xce",
    b"\xfe\xed\xfa\xcf",
    b"\xcf\xfa\xed\xfe",
    b"SQLite format 3\x00",
    b"PK\x03\x04",
    b"\x1f\x8b",
    b"7z\xbc\xaf\x27\x1c",

}

def is_allowed_path(path , cfg):
    name = path.name
    if name.startswith(".") or name.startswith("~$"):
        return False 

    ignore_dirs = cfg["ignore_dirs"]
    for part in path.parts:
        if part in ignore_dirs:
            return False 


    for pattern in cfg["ignore_files"]:
        if fnmatch.fnmatch(name , pattern):
            return False

    ext = path.suffix.lower()
    include_ext = [e.lower() for e in cfg.get("include_ext", []) if e]
    if include_ext and ext not in include_ext:
        return False
    exclude_ext = {e.lower() for e in cfg.get("exclude_ext", []) if e}
    if ext in exclude_ext:
        return False

    max_mb = cfg["settings"]["max_file_size_mb"]
    max_bytes = max_mb * 1024 * 1024

    try:
        if not path.is_file():
            return False
        size = path.stat().st_size
        if size ==0 or size > max_bytes:
            return False
    except OSError:
        return False
    return True

def binary_file(path, ext) :
    if ext == ".pdf" or ext == ".docx":
        return False

    try:
        f = open(path , "rb")
        head = f.read(512)
        f.close()

        if len(head) ==0:
           return True 
        for sig in binary_sig:
           if head.startswith(sig):
               return True
        if b"\x00" in head:
            return True
    except OSError:
        return True

    return False

def com_hash(path):
    h = hashlib.sha256()
    f = open(path , "rb")
    while True:
        block = f.read(65536)
        if not block:
            break
        h.update(block)
    f.close()
    return h.hexdigest()

def extract_text(path):
    ext = path.suffix.lower()
    if binary_file(path , ext):
        return ""

    raw = ""
    try:
        if ext == ".pdf":
            doc = pymupdf.open(path)
            pages_text = []
            for page in doc:
                pages_text.append(page.get_text("text"))
            doc.close()
            raw = "\n".join(pages_text)
        elif ext in (".docx", ".doc"):
            doc = docx.Document(path)
            para_text = []
            for p in doc.paragraphs:
                para_text.append(p.text)
            raw = "\n".join(para_text)
        else:
            raw = path.read_text(encoding="utf-8" , errors="ignore")
    except Exception:
        return ""

    if len(raw.strip()) < 20:
        return ""

    sample = raw[:1000]
    bad_chars =0
    for ch in sample:
        if not ch.isprintable() and ch not in ["\n" , "\r" , "\t"]:
            bad_chars +=1
    if (bad_chars / len(sample)) > 0.15:
        return ""

    return raw 

def chunk_text(text, size=170, overlap=30):
    words = text.split()
    if len(words) == 0:
        return []

    chunks = []
    step = size - overlap
    if step < 1:
        step = 1

    i = 0
    while i < len(words):
        chunk_words = words[i : i + size]
        chunk = " ".join(chunk_words)
        if len(chunk) >= 30:
            chunks.append(chunk)
        if i + size >= len(words):
            break
        i += step

    return chunks
    