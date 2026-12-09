package rag

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func ChunkMarkdown(docTitle, rawContent string, maxChildRunes, overlapRunes int) []ParentBlock {
	if maxChildRunes <= 0 {
		maxChildRunes = 250
	}
	if overlapRunes < 0 || overlapRunes >= maxChildRunes {
		overlapRunes = maxChildRunes / 5
	}

	secs := SplitMarkdown(rawContent)
	res := make([]ParentBlock, 0, len(secs))
	parentOrd := 0

	for _, item := range secs {
		if strings.TrimSpace(item.Body) == "" {
			continue
		}

		heading := strings.Join(item.Path, " > ")
		if heading == "" {
			heading = docTitle
		}

		parent := ParentBlock{
			Heading: heading,
			Content: item.Body,
			Ordinal: parentOrd,
		}
		parentOrd++

		rawChunks := splitSectionIntoChunks(item.Body, maxChildRunes, overlapRunes)
		for idx, raw := range rawChunks {
			parent.Chunks = append(parent.Chunks, ChildChunk{
				Ordinal:        idx,
				RawText:        raw,
				ContextualText: fmt.Sprintf("[文档: %s | 章节: %s]\n%s", docTitle, heading, raw),
			})
		}
		res = append(res, parent)
	}

	return res
}

// splitSectionIntoChunks 优先按段落边界贪心合并，保留完整表格，仅对超长非表格段落做安全滑窗切分。
func splitSectionIntoChunks(body string, maxRunes, overlapRunes int) []string {
	paras := strings.Split(body, "\n\n")
	var (
		chunks []string
		buf    []string
		bufLen int
	)

	flush := func() {
		if len(buf) == 0 {
			return
		}
		chunks = append(chunks, strings.Join(buf, "\n\n"))
		buf = nil
		bufLen = 0
	}

	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		pLen := utf8.RuneCountInString(p)
		isTable := strings.HasPrefix(p, "|")

		// 表格段落整体保留，不从中间劈碎。
		if isTable {
			flush()
			chunks = append(chunks, p)
			continue
		}

		// 单个非表格段落超过上限，走安全固定步长滑窗。
		if pLen > maxRunes {
			flush()
			chunks = append(chunks, slideRunes(p, maxRunes, overlapRunes)...)
			continue
		}

		// 贪心合并短段落。
		sepLen := 0
		if len(buf) > 0 {
			sepLen = 2
		}
		if bufLen+sepLen+pLen > maxRunes {
			flush()
		}
		buf = append(buf, p)
		bufLen += sepLen + pLen
	}
	flush()
	return chunks
}

func slideRunes(s string, maxRunes, overlapRunes int) []string {
	runes := []rune(s)
	step := maxRunes - overlapRunes
	var out []string
	for start := 0; start < len(runes); start += step {
		end := min(start+maxRunes, len(runes))
		out = append(out, string(runes[start:end]))
		if end == len(runes) {
			break
		}
	}
	return out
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
