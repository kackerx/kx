package rag

import (
	"context"

	"github.com/jackc/pgx/v5"
)

var (
	db  *pgx.Conn
	err error
)

func init() {
	db, err = pgx.Connect(context.Background(), "postgres://postgres:postgres@127.0.0.1:5432/kx_rag?sslmode=disable")
	if err != nil {
		panic(err)
	}
}

func QueryChildChunk(ctx context.Context) ([]*ChildChunk, error) {
	rows, err := db.Query(ctx, "select id, doc_id, parent_id, ordinal, allowed_roles, raw_text, contextual_text from kb_chunks")
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ChildChunk])
}

func AddChildChunk(ctx context.Context) (id int64, err error) {
	err = db.QueryRow(
		ctx,
		`insert into kb_chunks(id, doc_id, parent_id, ordinal, raw_text, contextual_text, embeding) values($1, $2, $3, $4, $5, $6) RETURNING id`,
		1, 1, 1, 1, "hehe", "dede").Scan(&id)
	return
}
