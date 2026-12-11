package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCreateTaskTool_Execute(t *testing.T) {
	tool := NewCreateTaskTool()
	ctx := context.Background()

	t.Run("valid 4 required fields", func(t *testing.T) {
		out, err := tool.Execute(ctx, json.RawMessage(`{
			"title": "修复支付504重放问题",
			"assignee_email": "assignee@example.com",
			"department": "研发部",
			"project": "Billing",
			"ddl": "2026-12-20"
		}`))
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !strings.Contains(out, "TASK-1001") || !strings.Contains(out, "Billing") {
			t.Fatalf("unexpected output: %s", out)
		}
	})

	badCases := []struct {
		name string
		args string
		want string
	}{
		{"missing ddl", `{"assignee_email":"user@example.com","department":"eng","project":"kx"}`, "缺少必填字段"},
		{"invalid email", `{"assignee_email":"not-an-email","department":"eng","project":"kx","ddl":"2026-12-20"}`, "assignee_email 格式非法"},
		{"invalid ddl format", `{"assignee_email":"user@example.com","department":"eng","project":"kx","ddl":"下周五"}`, "ddl 格式非法"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tool.Execute(ctx, json.RawMessage(tc.args))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}
}
