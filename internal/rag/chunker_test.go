package rag

import (
	"os"
	"strings"
	"testing"
)

func TestChunkMarkdown_TestdataDocs(t *testing.T) {
	docs := []struct {
		title string
		path  string
	}{
		{title: "2026年企业差旅与费用报销制度", path: "testdata/travel_policy.md"},
		{title: "ERP核心接口错误码与应急排查手册", path: "testdata/erp_errors.md"},
		{title: "2026研发序列职级薪酬与期权授予方案", path: "testdata/salary_confidential.md"},
	}

	for _, d := range docs {
		t.Run(d.title, func(t *testing.T) {
			raw, err := os.ReadFile(d.path)
			if err != nil {
				t.Fatalf("read %s: %v", d.path, err)
			}

			parents := ChunkMarkdown(d.title, string(raw), 220, 40)
			if len(parents) == 0 {
				t.Fatalf("expected non-empty parents")
			}

			for _, p := range parents {
				if strings.TrimSpace(p.Content) == "" {
					t.Fatalf("parent %q has empty content", p.Heading)
				}
				if len(p.Chunks) == 0 {
					t.Fatalf("parent %q has 0 chunks", p.Heading)
				}
				for _, c := range p.Chunks {
					if !strings.Contains(c.ContextualText, c.RawText) {
						t.Fatalf("ContextualText missing RawText: %q", c.ContextualText)
					}
					if !strings.HasPrefix(c.ContextualText, "[文档:") {
						t.Fatalf("ContextualText missing prefix: %q", c.ContextualText)
					}
					if len(c.AllowedRoles) != 0 {
						t.Fatalf("chunker must not hardcode AllowedRoles, got %v", c.AllowedRoles)
					}
				}
				t.Logf("Parent[%d] %s -> %d child(ren)", p.Ordinal, p.Heading, len(p.Chunks))
			}
		})
	}
}

func TestChunkMarkdown_TableIntactAndPronounContextualized(t *testing.T) {
	raw, err := os.ReadFile("testdata/travel_policy.md")
	if err != nil {
		t.Fatal(err)
	}
	parents := ChunkMarkdown("2026年企业差旅与费用报销制度", string(raw), 160, 30)

	var foundTable, foundPronounWithContext bool
	for _, p := range parents {
		for _, c := range p.Chunks {
			if strings.Contains(c.RawText, "| 一线城市 |") && strings.Contains(c.RawText, "| 其他城市 |") {
				foundTable = true
			}
			if strings.Contains(c.RawText, "该补贴标准仅适用于海外一线城市") &&
				strings.Contains(c.ContextualText, "海外出差与特殊补贴") {
				foundPronounWithContext = true
			}
		}
	}
	if !foundTable {
		t.Fatalf("expected markdown table to stay intact in a single chunk")
	}
	if !foundPronounWithContext {
		t.Fatalf("expected pronoun chunk to carry section contextual prefix")
	}
}
