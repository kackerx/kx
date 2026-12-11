package ingress

import "regexp"

// 预定义系统级意图常量（对标企业多域网关与 OpenAI Agents SDK Triage 模式）。
const (
	IntentChitchat    = "chitchat"    // 闲聊/寒暄：命中后直接 Bypass 主 Agent Loop
	IntentUnclear     = "unclear"     // 语义模糊：触发澄清反问
	IntentUnsupported = "unsupported" // 超出系统能力边界：显式拒识
)

// RouteConfig 对标 aurelio-labs/semantic-router 的 Route 定义：
// 同一份配置同时驱动 L1 确定性正则、L2 语义向量匹配与 L3 LLM 分类 + 必填槽位校验。
type RouteConfig struct {
	Name          string           // 正交意图枚举名，如 "travel_reimburse", "erp_troubleshoot", "chitchat"
	Description   string           // 给 L3 LLM 看的边界描述
	Patterns      []*regexp.Regexp // L1 确定性正则（支持命名捕获组自动填槽，如 `(?P<error_code>E-\d+)`）
	Utterances    []string         // L2 Semantic Router 典型口语/黑话样本
	RequiredSlots []string         // 必填槽位（缺失时触发澄清，并锁定多轮状态）
	BypassAgent   bool             // true 表示无需进入昂贵的主 Agent Loop（如 chitchat / 静态命令）
}

// SessionRoutingState 对标 LangGraph Explicit State Locking：
// 当多轮任务进入槽位追问阶段时，锁定当前意图，避免用户回复“东京”两个字被误判为闲聊或 unclear。
type SessionRoutingState struct {
	ActiveIntent   string         // 非空表示当前处于某意图的槽位收集/锁定状态
	CollectedSlots map[string]any // 多轮已收集到的槽位
}

// RouteDecision 是 Ingress 网关的统一结构化输出（含 Layer 埋点，便于 Tracing/Eval 统计各层命中率）。
type RouteDecision struct {
	Intent                string         `json:"intent"`
	NormalizedQuery       string         `json:"normalized_query"`
	Confidence            float64        `json:"confidence"`
	Slots                 map[string]any `json:"slots"`
	MissingSlots          []string       `json:"missing_slots"`
	NeedClarification     bool           `json:"need_clarification"`
	ClarificationQuestion string         `json:"clarification_question"`
	BypassAgent           bool           `json:"bypass_agent"`
	Layer                 string         `json:"layer"` // "L0_state_lock" | "L1_rule" | "L2_semantic" | "L3_llm"
}
