package rag

import (
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func ChunkMarkdown(docTitle, rawContent string, maxChildRunes, overlapRunes int) []ParentBlock {
	res := make([]ParentBlock, 0)
	secs := SplitMarkdown(rawContent)
	for i, item := range secs {
		if item.Body == "" {
			continue
		}
		parentBlock := ParentBlock{
			Heading: strings.Join(item.Path, ">"),
			Content: item.Body,
			Ordinal: i,
		}
		body := []rune(item.Body)
		if len(body) > maxChildRunes {
			rss := lo.Chunk(body, maxChildRunes)
			for i, chunks := range rss {
				newChunks := slices.Clone(chunks)
				if i != 0 {
					preChunks := rss[i-1]
					preOverlap := preChunks[len(preChunks)-overlapRunes:]
					newChunks = append(preOverlap, newChunks...)
				}
				if i != len(rss)-1 {
					nextChunks := rss[i+1]
					nextOverlap := nextChunks[:overlapRunes]
					newChunks = append(newChunks, nextOverlap...)
				}
				parentBlock.Chunks = append(parentBlock.Chunks, ChildChunk{
					ID:             0,
					DocID:          0,
					ParentID:       0,
					AllowedRoles:   []string{"all"},
					RawText:        string(newChunks),
					Ordinal:        i,
					ContextualText: fmt.Sprintf("[文档: %s | 章节: %s]\n%s", docTitle, strings.Join(item.Path, ">"), string(newChunks)),
				})
			}
		} else {
			parentBlock.Chunks = append(parentBlock.Chunks, ChildChunk{
				ID:             0,
				DocID:          0,
				ParentID:       0,
				AllowedRoles:   []string{"all"},
				RawText:        string(body),
				ContextualText: strings.Join(item.Path, ">"),
			})
		}
		res = append(res, parentBlock)
	}

	return res
}

type Section struct {
	Level int
	Title string
	Path  []string
	Body  string
}

func SplitMarkdown(md string) []Section {
	src := []byte(stripFrontMatter(md))
	doc := goldmark.DefaultParser().Parse(text.NewReader(src))

	var (
		sections []Section
		cur      *Section
		body     strings.Builder
		path     []string
	)

	flush := func() {
		if cur != nil {
			cur.Body = strings.TrimSpace(body.String())
			sections = append(sections, *cur)
			body.Reset()
		}
	}

	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok {
			flush()
			title := strings.TrimSpace(nodeText(h, src))
			for len(path) >= h.Level {
				path = path[:len(path)-1]
			}
			path = append(path, title)
			cur = &Section{Level: h.Level, Title: title, Path: append([]string(nil), path...)}
			continue
		}
		if cur != nil {
			body.WriteString(nodeText(n, src))
			body.WriteString("\n\n")
		}
	}
	flush()
	return sections
}

// nodeText：任意块级节点 → 纯文本（丢掉 **、[]()、` 等标记）
func nodeText(n ast.Node, src []byte) string {
	var b strings.Builder
	switch v := n.(type) {
	case *ast.Text:
		b.Write(v.Segment.Value(src))
		if v.SoftLineBreak() {
			b.WriteString("\n")
		}
	case *ast.String:
		b.Write(v.Value)
	case *ast.FencedCodeBlock:
		writeLines(&b, v.Lines(), src)
	case *ast.CodeBlock:
		writeLines(&b, v.Lines(), src)
	case *ast.ListItem:
		for c := v.FirstChild(); c != nil; c = c.NextSibling() {
			b.WriteString(nodeText(c, src))
		}
		b.WriteString("\n")
		return b.String()
	case *ast.CodeSpan:
		for c := v.FirstChild(); c != nil; c = c.NextSibling() {
			b.WriteString(nodeText(c, src))
		}
		return b.String()
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		b.WriteString(nodeText(c, src))
	}
	return b.String()
}

func writeLines(b *strings.Builder, lines *text.Segments, src []byte) {
	if lines == nil {
		return
	}
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(src))
	}
}

func stripFrontMatter(md string) string {
	if !strings.HasPrefix(md, "---") {
		return md
	}
	if i := strings.Index(md[3:], "\n---"); i >= 0 {
		return strings.TrimLeft(md[3+i+4:], "\r\n")
	}
	return md
}
