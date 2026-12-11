package ingress

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/kackerx/kx/internal/provider"
	"github.com/kackerx/kx/internal/schema"
)

// Glossary 领域词汇表：将企业黑话/缩写确定性地映射为标准术语（0ms 零成本）。
type Glossary map[string]string

func (g Glossary) Apply(input string) string {
	out := input
	for alias, canonical := range g {
		out = strings.ReplaceAll(out, alias, canonical)
	}
	return strings.TrimSpace(out)
}

// IntentRouter 实现业界标准四级瀑布路由：
// L0 显式状态锁（多轮补槽不误判） → L1 确定性规则/正则 → L2 Semantic Router（向量快速路由/闲聊短路） → L3 LLM 深度分类与填槽。
type IntentRouter struct {
	routes   []RouteConfig
	routeMap map[string]RouteConfig
	glossary Glossary
	semantic *SemanticMatcher
	llm      provider.LLMProvider
}

func NewIntentRouter(routes []RouteConfig, glossary Glossary, semantic *SemanticMatcher, llm provider.LLMProvider) *IntentRouter {
	rm := make(map[string]RouteConfig, len(routes))
	for _, r := range routes {
		rm[r.Name] = r
	}
	return &IntentRouter{
		routes:   routes,
		routeMap: rm,
		glossary: glossary,
		semantic: semantic,
		llm:      llm,
	}
}

// Route 执行四级入口瀑布路由与 Slot Filling 校验：
// 词汇表清洗 → L0 显式状态锁（多轮补槽/逃生舱） → L1 确定性规则 → L2 Semantic Router（闲聊短路） → L3 LLM 深度分类与填槽。
//
// 生产集成铁律：无论走哪一层（含 L2 闲聊短路或 L0/L3 缺槽反问），
// 上层网关都必须把本轮 User 输入与系统回复写入同一份 Session 历史账本，保证短期记忆不断片；
// 只是 BypassAgent/NeedClarification 路径不进入昂贵的重量级 ReAct 工具循环。
func (r *IntentRouter) Route(ctx context.Context, state *SessionRoutingState, rawInput string) (*RouteDecision, error) {
	// Step 0: 确定性词汇表清洗（0ms 零成本，先消解企业黑话/缩写）
	query := r.glossary.Apply(rawInput)

	// Step 1 (L0): 显式状态锁（对标 LangGraph Explicit State Locking）
	// 多轮追问中用户只回“东京”两字时，直接补槽，避免误判成闲聊或 unclear。
	if state != nil && state.ActiveIntent != "" {
		if r.isEscapeIntent(query) {
			// 逃生舱：用户显式取消/切换话题，立刻解锁并落回正常全量路由
			state.ActiveIntent = ""
			state.CollectedSlots = nil
		} else {
			merged, clarifyQ, err := r.fillSlotsWithLLM(ctx, state.ActiveIntent, state.CollectedSlots, query)
			if err != nil {
				return nil, err
			}
			missing := r.findMissingSlots(state.ActiveIntent, merged)
			intent := state.ActiveIntent
			if len(missing) > 0 {
				state.CollectedSlots = merged
				if clarifyQ == "" {
					clarifyQ = fmt.Sprintf("还需要补充以下必填信息：%v", missing)
				}
				return &RouteDecision{
					Intent:                intent,
					NormalizedQuery:       query,
					Confidence:            1.0,
					Slots:                 merged,
					MissingSlots:          missing,
					NeedClarification:     true,
					ClarificationQuestion: clarifyQ,
					Layer:                 "L0_state_lock",
				}, nil
			}
			// 必填槽位全部集齐：解锁放行进入下游执行！
			state.ActiveIntent = ""
			state.CollectedSlots = nil
			return &RouteDecision{
				Intent:          intent,
				NormalizedQuery: query,
				Confidence:      1.0,
				Slots:           merged,
				BypassAgent:     r.routeMap[intent].BypassAgent,
				Layer:           "L0_state_lock",
			}, nil
		}
	}

	// Step 2 (L1): 确定性正则/规则层（0ms、¥0，命中且必填槽位齐备直接放行）
	if dec, ok := r.matchL1Rule(query); ok && len(dec.MissingSlots) == 0 {
		return dec, nil
	}

	// Step 3 (L2): Semantic Router 向量快速路由（对标 aurelio-labs/semantic-router）
	// 高置信度命中闲聊（BypassAgent）或无需填槽的路由时，直接 0 LLM 成本返回！
	// 若命中了需要槽位的业务意图，则顺延交给 L3 抽取结构化槽位。
	if r.semantic != nil {
		routeName, score, ok, err := r.semantic.Match(ctx, query)
		if err != nil {
			return nil, fmt.Errorf("L2 semantic match: %w", err)
		}
		if ok {
			cfg := r.routeMap[routeName]
			if cfg.BypassAgent || len(cfg.RequiredSlots) == 0 {
				return &RouteDecision{
					Intent:          routeName,
					NormalizedQuery: query,
					Confidence:      score,
					Slots:           map[string]any{},
					BypassAgent:     cfg.BypassAgent,
					Layer:           "L2_semantic",
				}, nil
			}
		}
	}

	// Step 4 (L3): LLM 深度意图分类 + Slot Filling 兜底
	dec, err := r.classifyWithLLM(ctx, query)
	if err != nil {
		return nil, err
	}
	// 用确定性代码再核验一遍必填槽位，绝不盲信 LLM 自己填的 missing_slots！
	missing := r.findMissingSlots(dec.Intent, dec.Slots)
	dec.MissingSlots = missing
	if len(missing) > 0 {
		dec.NeedClarification = true
		if dec.ClarificationQuestion == "" {
			dec.ClarificationQuestion = fmt.Sprintf("继续办理前，请补充以下必填信息：%v", missing)
		}
		if state != nil {
			state.ActiveIntent = dec.Intent
			state.CollectedSlots = dec.Slots
		}
	}
	return dec, nil
}

// ──────────────────── 以下为已写好的确定性辅助方法与 L3 LLM 胶水 ────────────────────

func (r *IntentRouter) isEscapeIntent(query string) bool {
	for _, kw := range []string{"取消", "算了", "不办了", "退出", "/cancel"} {
		if strings.Contains(query, kw) {
			return true
		}
	}
	return false
}

// matchL1Rule 执行 L1 确定性正则匹配，并自动提取正则命名捕获组作为槽位。
func (r *IntentRouter) matchL1Rule(query string) (*RouteDecision, bool) {
	for _, cfg := range r.routes {
		for _, re := range cfg.Patterns {
			matches := re.FindStringSubmatch(query)
			if matches == nil {
				continue
			}
			slots := make(map[string]any)
			for idx, name := range re.SubexpNames() {
				if idx > 0 && name != "" && matches[idx] != "" {
					slots[name] = matches[idx]
				}
			}
			missing := r.findMissingSlots(cfg.Name, slots)
			return &RouteDecision{
				Intent:          cfg.Name,
				NormalizedQuery: query,
				Confidence:      1.0,
				Slots:           slots,
				MissingSlots:    missing,
				BypassAgent:     cfg.BypassAgent,
				Layer:           "L1_rule",
			}, true
		}
	}
	return nil, false
}

func (r *IntentRouter) findMissingSlots(intent string, slots map[string]any) []string {
	cfg, ok := r.routeMap[intent]
	if !ok {
		return nil
	}
	var missing []string
	for _, req := range cfg.RequiredSlots {
		val, exists := slots[req]
		if !exists || val == nil || fmt.Sprint(val) == "" {
			missing = append(missing, req)
		}
	}
	return missing
}

func (r *IntentRouter) classifyWithLLM(ctx context.Context, query string) (*RouteDecision, error) {
	if r.llm == nil {
		return &RouteDecision{
			Intent:          IntentUnclear,
			NormalizedQuery: query,
			Layer:           "L3_llm",
		}, nil
	}
	var b strings.Builder
	b.WriteString("你是企业 Agent 入口路由器，仅负责【规范化输入 + 意图分类 + 抽取槽位】，严禁直接回答业务问题。\n候选意图：\n")
	for _, cfg := range r.routes {
		fmt.Fprintf(&b, "- %s: %s (必填槽位: %v)\n", cfg.Name, cfg.Description, cfg.RequiredSlots)
	}
	b.WriteString("- unclear: 信息模糊需要澄清\n- unsupported: 超出能力范围拒识\n")
	b.WriteString("严格返回 JSON: {\"intent\",\"normalized_query\",\"confidence\",\"slots\",\"missing_slots\",\"need_clarification\",\"clarification_question\"}")

	resp, err := r.llm.Generate(ctx, schema.Messages{
		{Role: schema.RoleSystem, Content: b.String()},
		{Role: schema.RoleUser, Content: query},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("L3 classify llm: %w", err)
	}

	var dec RouteDecision
	if err := json.Unmarshal([]byte(resp.Content), &dec); err != nil {
		return nil, fmt.Errorf("parse L3 json: %w (raw=%q)", err, resp.Content)
	}
	if dec.Slots == nil {
		dec.Slots = make(map[string]any)
	}
	if dec.NormalizedQuery == "" {
		dec.NormalizedQuery = query
	}
	if cfg, ok := r.routeMap[dec.Intent]; ok {
		dec.BypassAgent = cfg.BypassAgent
	}
	dec.Layer = "L3_llm"
	return &dec, nil
}

// fillSlotsWithLLM 在 L0 状态锁激活时，结合已有槽位从用户新一轮简短回复中抽取补充槽位。
func (r *IntentRouter) fillSlotsWithLLM(ctx context.Context, activeIntent string, existing map[string]any, reply string) (map[string]any, string, error) {
	merged := make(map[string]any, len(existing))
	maps.Copy(merged, existing)

	if r.llm == nil {
		return merged, "", nil
	}
	cfg := r.routeMap[activeIntent]
	sys := fmt.Sprintf("当前用户正在办理意图 [%s]，必填槽位: %v，已收集槽位: %v。请从用户最新回复中抽取补充槽位，返回 JSON: {\"slots\": {...}, \"clarification_question\": \"若仍缺槽位则追问\"}。",
		activeIntent, cfg.RequiredSlots, existing)

	resp, err := r.llm.Generate(ctx, schema.Messages{
		{Role: schema.RoleSystem, Content: sys},
		{Role: schema.RoleUser, Content: reply},
	}, nil)
	if err != nil {
		return nil, "", fmt.Errorf("L0 fill slots llm: %w", err)
	}

	var out struct {
		Slots                 map[string]any `json:"slots"`
		ClarificationQuestion string         `json:"clarification_question"`
	}
	if err := json.Unmarshal([]byte(resp.Content), &out); err != nil {
		return nil, "", fmt.Errorf("parse L0 slots json: %w", err)
	}
	maps.Copy(merged, out.Slots)
	return merged, out.ClarificationQuestion, nil
}
