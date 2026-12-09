package rag

// Document 表示一篇待入库的原始知识文档。
type Document struct {
	ID           int64
	CollectionID string
	Title        string
	SourcePath   string
	ContentHash  string
	AllowedRoles []string
	RawContent   string
}

// ParentBlock 表示 Parent-Child 结构里的“父大块”（完整章节/段落，召回后喂给 LLM）。
type ParentBlock struct {
	ID      int64
	DocID   int64
	Heading string // 章节路径，如 "2026年企业差旅与费用报销制度 > 3. 海外出差与特殊补贴"
	Content string
	Ordinal int
	Chunks  []ChildChunk
}

// ChildChunk 表示实际建 BM25 + 向量索引的“子小块”。
type ChildChunk struct {
	ID             int64
	DocID          int64
	ParentID       int64
	Ordinal        int64
	AllowedRoles   []string
	RawText        string // 子块原文
	ContextualText string // 拼上文档/章节上下文前缀后的文本（同时用于 BM25 与 Embedding）
}
