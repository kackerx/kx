package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
)

const DefaultPGDSN = "postgres://postgres:postgres@127.0.0.1:5432/kx_rag?sslmode=disable"

// Store 封装 PostgreSQL (pgvector + ParadeDB pg_search) 的知识库读写与双路召回。
type Store struct {
	pool *pgxpool.Pool
}

func NewStore(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		dsn = DefaultPGDSN
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// IngestDocument 幂等入库单篇文档：
// 1. 算 content_hash：若 source_path 已存在且内容未变则直接跳过（省 Embedding 成本）；
// 2. 若内容有变更：在事务内删旧建新（ON DELETE CASCADE 自动清旧父子块）；
// 3. 切块 + 批量 Embedding + 事务写入 kb_documents / kb_parents / kb_chunks（并将 allowed_roles 下推到 chunk 表）。
func (s *Store) IngestDocument(ctx context.Context, doc Document, embedder Embedder) (skipped bool, err error) {
	if doc.CollectionID == "" {
		doc.CollectionID = "default"
	}
	if len(doc.AllowedRoles) == 0 {
		doc.AllowedRoles = []string{"all"}
	}

	sum := sha256.Sum256([]byte(doc.RawContent))
	doc.ContentHash = hex.EncodeToString(sum[:])

	// 1. 幂等检查：内容没变直接跳过，避免浪费 Embedding API 费用。
	var existingHash string
	err = s.pool.QueryRow(ctx,
		`SELECT content_hash FROM kb_documents WHERE source_path = $1`,
		doc.SourcePath,
	).Scan(&existingHash)
	if err == nil && existingHash == doc.ContentHash {
		return true, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("check existing doc: %w", err)
	}

	// 2. 切块并收集所有子块的 ContextualText，一次性批量向量化。
	parents := ChunkMarkdown(doc.Title, doc.RawContent, 220, 40)
	var textsToEmbed []string
	for _, p := range parents {
		for _, c := range p.Chunks {
			textsToEmbed = append(textsToEmbed, c.ContextualText)
		}
	}
	embeddings, err := embedder.Embed(ctx, textsToEmbed)
	if err != nil {
		return false, fmt.Errorf("embed chunks: %w", err)
	}

	// 3. 事务落盘三张表：先删旧文档（级联删旧块），再插新文档、父块与子块。
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `DELETE FROM kb_documents WHERE source_path = $1`, doc.SourcePath); err != nil {
		return false, fmt.Errorf("delete stale doc: %w", err)
	}

	var docID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO kb_documents (collection_id, title, source_path, content_hash, allowed_roles, raw_content)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`, doc.CollectionID, doc.Title, doc.SourcePath, doc.ContentHash, doc.AllowedRoles, doc.RawContent).Scan(&docID)
	if err != nil {
		return false, fmt.Errorf("insert kb_documents: %w", err)
	}

	embIdx := 0
	for _, p := range parents {
		var parentID int64
		err = tx.QueryRow(ctx, `
			INSERT INTO kb_parents (doc_id, heading, content, ordinal)
			VALUES ($1, $2, $3, $4)
			RETURNING id
		`, docID, p.Heading, p.Content, p.Ordinal).Scan(&parentID)
		if err != nil {
			return false, fmt.Errorf("insert kb_parents: %w", err)
		}

		for _, c := range p.Chunks {
			vec := pgvector.NewVector(embeddings[embIdx])
			embIdx++
			_, err = tx.Exec(ctx, `
				INSERT INTO kb_chunks (doc_id, parent_id, collection_id, allowed_roles, ordinal, raw_text, contextual_text, embedding)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			`, docID, parentID, doc.CollectionID, doc.AllowedRoles, c.Ordinal, c.RawText, c.ContextualText, vec)
			if err != nil {
				return false, fmt.Errorf("insert kb_chunks: %w", err)
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit tx: %w", err)
	}
	return false, nil
}

// SearchVector 稠密向量检索（pgvector 余弦距离 <=>），支持按 roles 做 ACL Pre-Filtering。
// roles 为空时不过滤权限；非空时使用 PostgreSQL 数组重叠操作符 `&&` 在检索阶段过滤。
func (s *Store) SearchVector(ctx context.Context, queryVec []float32, roles []string, topK int) ([]SearchHit, error) {
	if topK <= 0 {
		topK = 10
	}
	vec := pgvector.NewVector(queryVec)

	var (
		rows pgx.Rows
		err  error
	)
	if len(roles) > 0 {
		// pgvector 0.8+ 最佳实践：高过滤率 Pre-Filtering 开启 hnsw.iterative_scan，
		// 避免默认 ef_search 遍历提前停止导致凑不满 topK。
		// 必须放在只读事务里用 SET LOCAL，防止污染 pgxpool 中复用的连接！
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
		if err != nil {
			return nil, fmt.Errorf("begin vector ro tx: %w", err)
		}
		defer tx.Rollback(ctx)

		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
			return nil, fmt.Errorf("set iterative_scan: %w", err)
		}
		rows, err = tx.Query(ctx, `
			SELECT c.id, c.parent_id, c.doc_id, d.title, p.heading, c.raw_text, p.content,
			       1 - (c.embedding <=> $1) AS score
			FROM kb_chunks c
			JOIN kb_parents p   ON p.id = c.parent_id
			JOIN kb_documents d ON d.id = c.doc_id
			WHERE c.allowed_roles && $2
			ORDER BY c.embedding <=> $1
			LIMIT $3
		`, vec, roles, topK)
		if err != nil {
			return nil, fmt.Errorf("search vector with acl: %w", err)
		}
		defer rows.Close()
		return scanSearchHits(rows, "vector")
	}

	rows, err = s.pool.Query(ctx, `
		SELECT c.id, c.parent_id, c.doc_id, d.title, p.heading, c.raw_text, p.content,
		       1 - (c.embedding <=> $1) AS score
		FROM kb_chunks c
		JOIN kb_parents p   ON p.id = c.parent_id
		JOIN kb_documents d ON d.id = c.doc_id
		ORDER BY c.embedding <=> $1
		LIMIT $2
	`, vec, topK)
	if err != nil {
		return nil, fmt.Errorf("search vector: %w", err)
	}
	defer rows.Close()

	return scanSearchHits(rows, "vector")
}

// SearchBM25 稀疏关键词检索（ParadeDB pg_search 真 BM25 + 中文分词），同样支持 ACL Pre-Filtering。
func (s *Store) SearchBM25(ctx context.Context, query string, roles []string, topK int) ([]SearchHit, error) {
	if topK <= 0 {
		topK = 10
	}

	var (
		rows pgx.Rows
		err  error
	)
	if len(roles) > 0 {
		rows, err = s.pool.Query(ctx, `
			SELECT c.id, c.parent_id, c.doc_id, d.title, p.heading, c.raw_text, p.content,
			       pdb.score(c.id) AS score
			FROM kb_chunks c
			JOIN kb_parents p   ON p.id = c.parent_id
			JOIN kb_documents d ON d.id = c.doc_id
			WHERE c.contextual_text ||| $1
			  AND c.allowed_roles && $2
			ORDER BY pdb.score(c.id) DESC
			LIMIT $3
		`, query, roles, topK)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT c.id, c.parent_id, c.doc_id, d.title, p.heading, c.raw_text, p.content,
			       pdb.score(c.id) AS score
			FROM kb_chunks c
			JOIN kb_parents p   ON p.id = c.parent_id
			JOIN kb_documents d ON d.id = c.doc_id
			WHERE c.contextual_text ||| $1
			ORDER BY pdb.score(c.id) DESC
			LIMIT $2
		`, query, topK)
	}
	if err != nil {
		return nil, fmt.Errorf("search bm25: %w", err)
	}
	defer rows.Close()

	return scanSearchHits(rows, "bm25")
}

func scanSearchHits(rows pgx.Rows, source string) ([]SearchHit, error) {
	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(
			&h.ChunkID, &h.ParentID, &h.DocID,
			&h.DocTitle, &h.Heading, &h.ChunkText, &h.ParentContent,
			&h.Score,
		); err != nil {
			return nil, fmt.Errorf("scan search hit: %w", err)
		}
		h.Source = source
		hits = append(hits, h)
	}
	return hits, rows.Err()
}
