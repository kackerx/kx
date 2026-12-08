package contextmgr

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kackerx/kx/internal/schema"
)

func TestCompactor_BelowThreshold_NoMutation(t *testing.T) {
	c := NewCompactor(1000, 4)
	msgs := schema.Messages{
		{Role: schema.RoleSystem, Content: "sys"},
		{Role: schema.RoleUser, Content: "hello"},
	}

	got := c.Compact(context.Background(), msgs)
	if len(got) != len(msgs) || got[0] != msgs[0] || got[1] != msgs[1] {
		t.Fatalf("expected original slice untouched when below MaxChar (to preserve KV cache)")
	}
}

func TestCompactor_FoldsOldAndTruncatesUTF8HeadTail(t *testing.T) {
	c := NewCompactor(500, 2)

	oldToolOut := strings.Repeat("旧日志", 200)    // 600 runes (>200), outside working memory
	oldAsstOut := strings.Repeat("旧思考", 200)    // 600 runes (>200), outside working memory
	recentToolOut := strings.Repeat("中", 1200)  // 1200 runes (>1000), inside working memory (UTF-8 multi-byte!)

	msgs := schema.Messages{
		{Role: schema.RoleSystem, Content: "system rules"},
		{Role: schema.RoleUser, Content: "原始用户任务"},
		{Role: schema.RoleAssistant, Content: oldAsstOut, ToolCalls: []schema.ToolCall{{ID: "c1", Name: "t1"}}},
		{Role: schema.RoleTool, ToolCallID: "c1", Content: oldToolOut},
		{Role: schema.RoleAssistant, Content: "最近一步", ToolCalls: []schema.ToolCall{{ID: "c2", Name: "t2"}}},
		{Role: schema.RoleTool, ToolCallID: "c2", Content: recentToolOut},
	}

	got := c.Compact(context.Background(), msgs)

	// Original slice must not be mutated in-place.
	if msgs[3].Content != oldToolOut || msgs[5].Content != recentToolOut {
		t.Fatalf("Compact mutated original messages in-place")
	}

	// System and original user task remain intact.
	if got[0].Content != "system rules" || got[1].Content != "原始用户任务" {
		t.Fatalf("system or user message altered: %q / %q", got[0].Content, got[1].Content)
	}

	// Old assistant & old tool outside working memory should be folded.
	if !strings.Contains(got[2].Content, "已折叠") {
		t.Fatalf("expected old assistant content folded, got len=%d", len(got[2].Content))
	}
	if !strings.Contains(got[3].Content, "被清理") {
		t.Fatalf("expected old tool output cleared, got len=%d", len(got[3].Content))
	}

	// Recent large Chinese tool output should be head-tail truncated AND remain valid UTF-8.
	if !utf8.ValidString(got[5].Content) {
		t.Fatalf("head-tail truncation split a UTF-8 rune and produced invalid UTF-8")
	}
	if !strings.Contains(got[5].Content, "截断") {
		t.Fatalf("expected recent oversized tool output to be head-tail truncated")
	}
}

func TestCompactor_RewindsSplitToProtectAtomicToolTurn(t *testing.T) {
	// RetainLastMsgs = 2 would naively set protectStartIndex = 6 - 2 = 4 (Tool2),
	// splitting Assistant(c1,c2) + Tool1 + Tool2 in half.
	// Rewind must pull protectStartIndex back to index 2 (Assistant), keeping BOTH Tool1 & Tool2 protected.
	c := NewCompactor(300, 2)

	tool1Out := strings.Repeat("A", 300) // >200 (would be cleared if outside), <=1000 (intact if protected)
	tool2Out := strings.Repeat("B", 300)

	msgs := schema.Messages{
		{Role: schema.RoleSystem, Content: "sys"},
		{Role: schema.RoleUser, Content: "task"},
		{Role: schema.RoleAssistant, Content: "calling 2 tools", ToolCalls: []schema.ToolCall{
			{ID: "c1", Name: "t1"},
			{ID: "c2", Name: "t2"},
		}},
		{Role: schema.RoleTool, ToolCallID: "c1", Content: tool1Out},
		{Role: schema.RoleTool, ToolCallID: "c2", Content: tool2Out},
		{Role: schema.RoleUser, Content: "follow-up"},
	}

	got := c.Compact(context.Background(), msgs)

	if got[3].Content != tool1Out {
		t.Fatalf("Tool1 should have been protected by atomic turn rewind, got: %q", got[3].Content)
	}
	if got[4].Content != tool2Out {
		t.Fatalf("Tool2 should remain protected, got: %q", got[4].Content)
	}
}
