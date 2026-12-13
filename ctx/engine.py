import numpy as np
from fastembed import TextEmbedding
from ctx.config import vector_dir, dim


class SearchEngine:
    def __init__(self, cfg):
        self.model_name = cfg["settings"]["model"]
        self.threads = cfg["settings"]["threads"]
        self.model = None

    def get_model(self):
        if self.model is None:
            self.model = TextEmbedding(model_name=self.model_name, threads=self.threads)
        return self.model

    def embed(self, texts):
        if len(texts) == 0:
            return np.empty((0, dim), dtype=np.float32)
        model = self.get_model()
        vecs = list(model.embed(texts, batch_size=16))
        return np.asarray(vecs, dtype=np.float32)

    def query(self, q, store, top_k=5, rrf_k=60):
        active = store.get_active_rows()
        if len(active) == 0 or not vector_dir.exists():
            return []

        row_bytes = dim * 4
        total_rows = vector_dir.stat().st_size // row_bytes
        mm = np.memmap(vector_dir, dtype=np.float32, mode="r", shape=(total_rows, dim))

        active_row_ids = []
        for item in active:
            active_row_ids.append(item[0])

        active_indices = np.array(active_row_ids, dtype=np.int64)
        q_vec = self.embed([q])[0]

        # Compare query vector against all saved vectors
        dense_scores = mm[active_indices] @ q_vec
        dense_order = np.argsort(-dense_scores)

        dense_ranks = {}
        rank = 0
        for idx in dense_order:
            v_row = int(active_indices[idx])
            dense_ranks[v_row] = rank
            rank += 1

        fts_hits = store.search_fts(q, limit=100)
        sparse_ranks = {}
        rank = 0
        for v_row in fts_hits.keys():
            sparse_ranks[v_row] = rank
            rank += 1

        scored = []
        for item in active:
            v_row = item[0]
            path = item[1]
            chunk_idx = item[2]
            text = item[3]

            d_rank = dense_ranks.get(v_row, 10000)
            s_rank = sparse_ranks.get(v_row, 10000)
            rrf = (1.0 / (rrf_k + d_rank)) + (1.0 / (rrf_k + s_rank))
            scored.append((rrf, v_row, path, chunk_idx, text))

        scored.sort(key=lambda x: x[0], reverse=True)

        vec_to_pos = {}
        pos = 0
        for v_row in active_indices:
            vec_to_pos[int(v_row)] = pos
            pos += 1

        results = []
        top_slice = scored[:top_k]
        for entry in top_slice:
            rrf = entry[0]
            v_row = entry[1]
            path = entry[2]
            chunk_idx = entry[3]
            text = entry[4]

            results.append({
                "path": path,
                "chunk_index": chunk_idx,
                "text": text,
                "rrf_score": rrf,
                "semantic_score": float(dense_scores[vec_to_pos[v_row]]),
                "bm25_score": fts_hits.get(v_row, 0.0),
            })

        return results 
