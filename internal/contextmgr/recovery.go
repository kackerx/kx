package contextmgr

import (
	"fmt"
	"strings"
)

func NewRecoveryManager() *RecoveryManager { return &RecoveryManager{} }

// 错误自愈: 上下文感知的Error Recovery
type RecoveryManager struct{}

// 简单实现字符串匹配
func (rm *RecoveryManager) AnalyzeAndInject(toolName, rawError string) string {
	var hint string

	switch toolName {
	case "edit_file":
		if strings.Contains(rawError, "未找到old_text") ||
			strings.Contains(rawError, "找不到代码片段") {
			hint = "提供的old_text与文件当前内容不一致, 可能缺少缩进, 请先使用`read_file`重新确认后再发起编辑"
		} else if strings.Contains(rawError, "处相似代码") {
			hint = "old_text不够具体, 命中了多个代码块, 请增加上下相邻代码确保替换唯一性"
		}
	case "read_file", "write_file":
		if strings.Contains(rawError, "no such file or directory") {
			hint = "路径似乎不正确, 不要凭空猜测, 先试用`bash`执行`ls -al`或`find . -name`去确认目录和文件"
		} else if strings.Contains(rawError, "permission denied") {
			hint = "你没有权限, 请检查工具做限制, 或让用户手动执行相关命令"
		}
	case "bash":
		if strings.Contains(rawError, "command not found") {
			hint = "命令未安装? 请思考是否有替代命令, 或者先编写脚本或者执行安装命令"
		}
	}

	if hint == "" {
		return rawError
	}
	return fmt.Sprintf("%s, 救援指南: %s", rawError, hint)
}
