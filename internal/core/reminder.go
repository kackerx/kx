package core

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"log/slog"

	"github.com/kackerx/kx/internal/schema"
)

type ReminderInjector struct {
	consecutiveFailures map[string]int
}

func NewReminderInjector() *ReminderInjector {
	return &ReminderInjector{make(map[string]int)}
}

// func NewReminderInjector() *ReminderInjector {
// 	return &ReminderInjector{make(map[string]int)}
// }

func generateFingerprint(toolName string, args []byte) string {
	hasher := md5.New()
	hasher.Write([]byte(toolName))
	hasher.Write(args)
	return hex.EncodeToString(hasher.Sum(nil))
}

func (r *ReminderInjector) CheckAndInject(ctx context.Context, lastToolCall schema.ToolCall, lastResult schema.ToolResult) *schema.Message {
	if !lastResult.IsError {
		r.consecutiveFailures = make(map[string]int)
		return nil
	}

	fingerprint := generateFingerprint(lastToolCall.Name, lastToolCall.Arguments)
	r.consecutiveFailures[fingerprint]++
	failCount := r.consecutiveFailures[fingerprint]

	if failCount < 3 {
		return nil
	}

	slog.WarnContext(ctx, "[core] reminder 死循环干预", "tool_name", lastToolCall.Name, "tool_args", string(lastToolCall.Arguments))
	nudgeMsg := fmt.Sprintf(`[SYSTEM REMINDER]
你似乎陷入了死循环, 连续 %d 次使用相同工具调用 %s 工具失败
请停止无效重试! 避免注意力被报错过渡吸引
你需要:
1. 停止猜测参数, 跳出局部思维
2. 彻底改变你的策略
3. 如果最终无法自己解决, 请结束任务寻求用户帮助
`, failCount, lastToolCall.Name)
	return &schema.Message{
		Role:    schema.RoleUser,
		Content: nudgeMsg,
	}
}
