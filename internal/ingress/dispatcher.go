package ingress

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
)

// SessionStore 依赖倒置接口（对应 core.Session）：保证所有路由分支共享同一本对话账本不断片。
type SessionStore interface {
	Append(msgs ...*schema.Message)
	GetHistory() schema.Messages
}

// DirectHandler 刚性表单直通执行器（如已集齐 4 个必填槽位的 create_task，无需再绕一圈主 ReAct）。
type DirectHandler func(ctx context.Context, slots map[string]any) (string, error)

// ScopedAgentRunner 按意图缩小工具子集与专属 Prompt 后的主 ReAct Agent 执行器。
type ScopedAgentRunner interface {
	RunWithIntent(ctx context.Context, sess SessionStore, dec *RouteDecision) (string, error)
}

// Dispatcher 是企业 Agent 网关总控：串联 Session 账本 + IntentRouter + 5 条确定性下游分支。
type Dispatcher struct {
	router         *IntentRouter
	fastLLM        provider.LLMProvider // 闲聊/轻量回复用便宜快模型（tools=nil）
	directHandlers map[string]DirectHandler
	agentRunner    ScopedAgentRunner
}

func NewDispatcher(
	router *IntentRouter,
	fastLLM provider.LLMProvider,
	agentRunner ScopedAgentRunner,
	directHandlers map[string]DirectHandler,
) *Dispatcher {
	return &Dispatcher{
		router:         router,
		fastLLM:        fastLLM,
		directHandlers: directHandlers,
		agentRunner:    agentRunner,
	}
}

// HandleTurn 处理一轮完整用户输入：
// 铁律：无论走哪条分支（拒识 / 澄清 / 闲聊快通道 / 刚性直调 / 主 ReAct），
// 本轮 User 与 Assistant 都会写入同一份 Session 账本，保证短期记忆永远不断片。
func (d *Dispatcher) HandleTurn(ctx context.Context, sess SessionStore, state *SessionRoutingState, rawInput string) (reply string, dec *RouteDecision, err error) {
	// 1. 无论走哪条路，先把用户原话记进统一 Session 账本
	sess.Append(&schema.Message{Role: schema.RoleUser, Content: rawInput})

	// 2. 过四级瀑布路由（L0 锁态 → L1 规则 → L2 语义 → L3 LLM）
	dec, err = d.router.Route(ctx, state, rawInput)
	if err != nil {
		return "", nil, err
	}

	// 3. 根据 dec 做确定性 5 分支分发
	switch {
	// 分支 1：明确超出系统能力边界 -> 礼貌拒识，不消耗主 Agent Token
	case dec.Intent == IntentUnsupported:
		reply = "抱歉，该请求超出当前助手的业务处理范围。如需帮助请联系人工客服。"
		sess.Append(&schema.Message{Role: schema.RoleAssistant, Content: reply})
		return reply, dec, nil

	// 分支 2：语义模糊或缺少必填槽位 -> 短路反问澄清，等待用户下一轮触发 L0 状态锁补槽
	case dec.NeedClarification || dec.Intent == IntentUnclear:
		reply = dec.ClarificationQuestion
		if reply == "" {
			reply = "能再补充说明一下您的具体需求吗？"
		}
		sess.Append(&schema.Message{Role: schema.RoleAssistant, Content: reply})
		return reply, dec, nil

	// 分支 3：闲聊短路（BypassAgent=true）-> 带上 Session 历史走便宜快模型（tools=nil），不断片又省 90% 成本！
	case dec.BypassAgent:
		msgs := schema.Messages{{Role: schema.RoleSystem, Content: "你是友善简洁的企业助手，自然回复用户的日常寒暄。"}}
		msgs = append(msgs, sess.GetHistory()...)
		resp, err := d.fastLLM.Generate(ctx, msgs, nil)
		if err != nil {
			return "", dec, fmt.Errorf("fast chitchat llm: %w", err)
		}
		sess.Append(resp)
		return resp.Content, dec, nil

	// 分支 4：刚性表单直通车道（已凑齐全部必填槽位 -> 直接确定性执行工具落单，零幻觉零多余步数）
	case d.directHandlers[dec.Intent] != nil:
		out, err := d.directHandlers[dec.Intent](ctx, dec.Slots)
		if err != nil {
			// 工具层护栏拦截报错（如邮箱/DDL格式非法）-> 转回可读提示写入 Session，让用户修正
			reply = fmt.Sprintf("执行失败：%v", err)
			sess.Append(&schema.Message{Role: schema.RoleAssistant, Content: reply})
			return reply, dec, nil
		}
		sess.Append(&schema.Message{Role: schema.RoleAssistant, Content: out})
		return out, dec, nil

	// 分支 5：复杂探索型业务 -> 按 dec.Intent 缩小专属工具子集 + 专属 System Prompt，交进主 core.Run ReAct 循环！
	default:
		if d.agentRunner == nil {
			return "", dec, fmt.Errorf("no agent runner configured for intent %q", dec.Intent)
		}
		reply, err = d.agentRunner.RunWithIntent(ctx, sess, dec)
		if err != nil {
			return "", dec, err
		}
		return reply, dec, nil
	}
}

// FormatSlotsHint 辅助函数：把 Ingress 已经提取好的结构化 Slots 拼进主 Agent 上下文，避免主 Agent 重复向用户要参数。
func FormatSlotsHint(dec *RouteDecision) string {
	if dec == nil || len(dec.Slots) == 0 {
		return ""
	}
	bs, _ := json.Marshal(dec.Slots)
	return fmt.Sprintf("[已识别意图: %s | 已提取参数: %s]", dec.Intent, string(bs))
}
