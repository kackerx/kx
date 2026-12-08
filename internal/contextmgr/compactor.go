package contextmgr

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/kackerx/kx/internal/schema"
)

func NewCompactor(maxChar, retainLastMsgs int) *Compactor {
	return &Compactor{
		MaxChar:        maxChar,
		RetainLastMsgs: retainLastMsgs,
	}
}

type Compactor struct {
	MaxChar        int
	RetainLastMsgs int // Working Memory 保护区: 最近N条消息
}

func (c *Compactor) Compact(ctx context.Context, msgs schema.Messages) schema.Messages {
	currentLen := c.estimateLength(msgs)

	if currentLen < c.MaxChar {
		return msgs
	}

	var compacted schema.Messages
	msgCount := len(msgs)
	// 受保护的Working Memory起始索引
	protectStartIndex := max(msgCount-c.RetainLastMsgs, 1)
	for protectStartIndex > 1 && msgs[protectStartIndex].IsTool() {
		protectStartIndex--
	}

	for i, msg := range msgs {
		newMsg := *msg
		isInWorkingMemory := i >= protectStartIndex

		// 双重降级防线
		charMsg := []rune(newMsg.Content)
		if msg.IsTool() {
			if !isInWorkingMemory {
				if len(charMsg) > 200 {
					newMsg.Content = fmt.Sprintf("...[早起工具输出被清理, 原始长度: %d]...", len(charMsg))
				}
			} else {
				// 短期记忆, 单条过大也要截断防OOM(Head-Tail Truncation)
				const maxKeep = 1000
				if len(charMsg) > maxKeep {
					head := string(charMsg[:500])
					tail := string(charMsg[len(charMsg)-500:])
					newMsg.Content = fmt.Sprintf("%s\n\n...[内容过长截断%d字节]...\n\n%s", head, len(charMsg)-maxKeep, tail)
				}
			}

		} else if msg.IsAssistant() && !isInWorkingMemory && len(charMsg) > 200 {
			newMsg.Content = "...[早期推理过程已折叠]..."
		}

		compacted = append(compacted, &newMsg)
	}

	slog.WarnContext(ctx, "[context] compacted", "old", currentLen, "new", c.estimateLength(compacted))
	return compacted
}

// 建议总字符长度计算
func (c *Compactor) estimateLength(msgs schema.Messages) int {
	var length int
	for _, msg := range msgs {
		length += len([]rune(msg.Content)) + len([]rune(msg.ReasoningContent))
		for _, tool := range msg.ToolCalls {
			length += len([]rune(tool.Name)) + len((tool.Arguments))
		}
	}

	return length
}
