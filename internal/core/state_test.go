package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kackerx/kx/internal/tools"
)

func TestRunState_G4CPlan_CheckpointEvidence_ReplanGuard_And_FactState(t *testing.T) {
	ctx := context.Background()
	state := NewRunState(2) // 最多允许 Re-plan 2 次
	planTool := tools.NewUpdatePlanTool(&runStatePlanAdapter{state: state})

	// 1. 初始化 G4C 计划
	out, err := planTool.Execute(ctx, json.RawMessage(`{
		"op": "init",
		"goal": "处理订单 10086 自动退款",
		"done_criteria": "订单已全额退款并拿到退款单号",
		"constraints": ["严禁在504状态未知时重复调用退款接口", "单笔退款不超过500元"],
		"steps": [
			{"id":"S1","action":"查询订单 10086 状态","checkpoint_criteria":"确认订单未发货且金额<=500"},
			{"id":"S2","action":"调用旧版退款接口 v1","checkpoint_criteria":"拿到 refund_id"}
		]
	}`))
	if err != nil {
		t.Fatalf("init plan failed: %v", err)
	}
	if !strings.Contains(out, "处理订单 10086 自动退款") {
		t.Fatalf("unexpected rendered state:\n%s", out)
	}

	// 2. 尝试不提供 Evidence 就谎报 S1 完工 -> 必须被 Checkpoint 护栏拦截！
	if _, err := planTool.Execute(ctx, json.RawMessage(`{"op":"complete","step_id":"S1","evidence":""}`)); err == nil {
		t.Fatalf("expected checkpoint guard to reject completion without evidence")
	}

	// 3. 模拟查订单成功：更新 FactState + ActionRecord，再带真实 Evidence 打卡完成 S1
	state.UpsertFact("order_10086_status", "PAID_NOT_SHIPPED (amount=50)", FactConfirmed, "call_get_order_1")
	state.RecordAction(ActionRecord{
		StepIndex: 0, ToolCallID: "call_get_order_1", ToolName: "get_order",
		Success: true, Retryable: true, Duration: 42 * time.Millisecond,
		Summary: "确认订单 10086 未发货，实付 50 元，符合自动退款额度",
	})
	if _, err := planTool.Execute(ctx, json.RawMessage(`{"op":"complete","step_id":"S1","evidence":"call_get_order_1 返回 PAID_NOT_SHIPPED, 50元"}`)); err != nil {
		t.Fatalf("complete S1 with evidence failed: %v", err)
	}

	// 4. S2 发现旧版 v1 接口已下线报 410 -> 触发 Re-plan（必须保留已完成的 S1，并自动记录 rejected 教训！）
	out, err = planTool.Execute(ctx, json.RawMessage(`{
		"op": "replan",
		"reason": "退款接口 v1 已废弃返回 410 Gone，需改走 v2 幂等退款接口",
		"steps": [
			{"id":"S2_v2","action":"使用幂等键调用 v2 退款接口","checkpoint_criteria":"拿到 refund_id"}
		]
	}`))
	if err != nil {
		t.Fatalf("replan #1 failed: %v", err)
	}
	if len(state.Plan.Steps) != 2 || state.Plan.Steps[0].ID != "S1" || state.Plan.Steps[0].Status != StepDone {
		t.Fatalf("replan must preserve completed step S1, got: %+v", state.Plan.Steps)
	}
	if !strings.Contains(out, "[rejected]") || !strings.Contains(out, "410 Gone") {
		t.Fatalf("replan lesson should be recorded as rejected fact, got:\n%s", out)
	}

	// 5. 第 2 次 Re-plan 允许，第 3 次必须触发 maxReplans(2) 硬熔断！
	if _, err := planTool.Execute(ctx, json.RawMessage(`{"op":"replan","reason":"v2 超时需先查状态","steps":[{"id":"S3","action":"调 query_refund_status"}]}`)); err != nil {
		t.Fatalf("replan #2 failed: %v", err)
	}
	if _, err := planTool.Execute(ctx, json.RawMessage(`{"op":"replan","reason":"继续换路","steps":[{"id":"S4","action":"再试"}]}`)); err == nil || !strings.Contains(err.Error(), "熔断") {
		t.Fatalf("replan #3 should hit maxReplans circuit breaker, got err=%v", err)
	}

	t.Logf("最终渲染给 LLM 的 <run_state> 上下文块:\n%s", state.RenderContextBlock())
}
