-- M4 RAG 最佳实践最小 3 表模型（PostgreSQL + pgvector + ParadeDB pg_search BM25）
-- 设计要点：
-- 1. kb_documents: 文档元数据、content_hash 幂等防重、ACL 权限
-- 2. kb_parents:   Parent-Child 的父大块（保留完整章节/表格上下文给 LLM 看）
-- 3. kb_chunks:    检索索引子小块（Contextual 前缀 + BM25 索引 + 1024维 HNSW + 反范式下推 ACL 零 JOIN Pre-Filtering）

CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_search;

CREATE TABLE IF NOT EXISTS kb_documents (
    id            BIGSERIAL   PRIMARY KEY,
    collection_id TEXT        NOT NULL DEFAULT 'default',
    title         TEXT        NOT NULL,
    source_path   TEXT        NOT NULL UNIQUE,
    content_hash  TEXT        NOT NULL,
    allowed_roles TEXT[]      NOT NULL DEFAULT ARRAY['all'],
    raw_content   TEXT        NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS kb_parents (
    id         BIGSERIAL   PRIMARY KEY,
    doc_id     BIGINT      NOT NULL REFERENCES kb_documents(id) ON DELETE CASCADE,
    heading    TEXT        NOT NULL DEFAULT '',
    content    TEXT        NOT NULL,
    ordinal    INT         NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_kb_parents_doc ON kb_parents(doc_id, ordinal);

CREATE TABLE IF NOT EXISTS kb_chunks (
    id              BIGSERIAL    PRIMARY KEY,
    doc_id          BIGINT       NOT NULL REFERENCES kb_documents(id) ON DELETE CASCADE,
    parent_id       BIGINT       NOT NULL REFERENCES kb_parents(id)   ON DELETE CASCADE,
    collection_id   TEXT         NOT NULL DEFAULT 'default',
    -- 反范式下推权限字段：让 HNSW 向量检索与 BM25 检索单表直接做 ACL Pre-Filtering，避免三表 JOIN
    allowed_roles   TEXT[]       NOT NULL DEFAULT ARRAY['all'],
    ordinal         INT          NOT NULL,
    raw_text        TEXT         NOT NULL,
    contextual_text TEXT         NOT NULL,
    embedding       vector(1024),
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_kb_chunks_parent ON kb_chunks(parent_id);
CREATE INDEX IF NOT EXISTS idx_kb_chunks_roles  ON kb_chunks USING gin (allowed_roles);

-- 1. 稠密向量索引（pgvector HNSW，余弦距离；1024 维适配 BAAI/bge-m3 与 Qwen3-Embedding-0.6B）
CREATE INDEX IF NOT EXISTS idx_kb_chunks_embedding_hnsw
    ON kb_chunks USING hnsw (embedding vector_cosine_ops)
    WITH (m = 16, ef_construction = 64);

-- 2. 稀疏全文索引（ParadeDB pg_search 真 BM25 + 中文分词）
CREATE INDEX IF NOT EXISTS idx_kb_chunks_bm25
    ON kb_chunks USING bm25 (
        id,
        (contextual_text::pdb.chinese_compatible),
        collection_id
    );
