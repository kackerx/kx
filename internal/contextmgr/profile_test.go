package contextmgr

import (
	"strings"
	"testing"
	"time"
)

func TestProfileStore_4CPromotion_Decay_And_ConflictResolution(t *testing.T) {
	store := NewProfileStore()
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	// 1. 单次隐式行为推断（如用户点了一次低价商品）-> 4C 分数低，只能进 candidate 候补层，绝不直接污染上下文！
	p1 := store.Observe(ObserveInput{
		Dimension: DimDecision, Domain: GlobalDomain, Key: "budget_style", Value: "极致性价比",
		Source: SourceBehaviorInference, ContextTag: "shopping", ObservedAt: base,
	})
	if p1.Lifecycle != ProfileCandidate {
		t.Fatalf("single behavior inference should stay candidate, got %s (score=%.2f)", p1.Lifecycle, p1.Confidence)
	}
	if block := store.RenderContextBlock(GlobalDomain); block != "" {
		t.Fatalf("candidate profile must NOT be injected into context, got:\n%s", block)
	}

	// 2. 跨天(Continuity) + 跨场景(CrossContext) + 多次历史表达(Count + Confirmation) -> 4C 稳定分跨过 0.65，正式晋升 Active！
	store.Observe(ObserveInput{
		Dimension: DimDecision, Domain: GlobalDomain, Key: "budget_style", Value: "极致性价比",
		Source: SourceHistoricalExplicit, ContextTag: "procurement", ObservedAt: base.Add(5 * 24 * time.Hour),
	})
	pActive := store.Observe(ObserveInput{
		Dimension: DimDecision, Domain: GlobalDomain, Key: "budget_style", Value: "极致性价比",
		Source: SourceHistoricalExplicit, ContextTag: "daily_expense", ObservedAt: base.Add(10 * 24 * time.Hour),
	})
	if pActive.Lifecycle != ProfileActive {
		t.Fatalf("expected promotion to active after 4C satisfied, got %s (score=%.2f)", pActive.Lifecycle, pActive.Confidence)
	}

	// 3. 冲突仲裁 A：领域画像 > 全局画像
	// 全局是“极致性价比”，但在“带父母出游(family_travel)”域用户当前明确表达“首选直飞商务舱，不看价格”
	store.Observe(ObserveInput{
		Dimension: DimDecision, Domain: "family_travel", Key: "budget_style", Value: "首选直飞舒适，不限预算",
		Source: SourceCurrentTurnExplicit, ContextTag: "family_trip", ObservedAt: base.Add(12 * 24 * time.Hour),
	})

	globalRes := store.ResolveEffective(GlobalDomain)
	if len(globalRes) != 1 || globalRes[0].Value != "极致性价比" {
		t.Fatalf("global domain should keep global profile, got %+v", globalRes)
	}
	travelRes := store.ResolveEffective("family_travel")
	if len(travelRes) != 1 || travelRes[0].Value != "首选直飞舒适，不限预算" {
		t.Fatalf("domain profile must override global profile, got %+v", travelRes)
	}

	// 4. 冲突仲裁 B：用户显式纠正直接淘汰旧画像！
	store.Observe(ObserveInput{
		Dimension: DimPreference, Domain: GlobalDomain, Key: "reply_style", Value: "详细科普长文",
		Source: SourceCurrentTurnExplicit, ContextTag: "qa", ObservedAt: base.Add(12 * 24 * time.Hour),
	})
	store.Observe(ObserveInput{
		Dimension: DimPreference, Domain: GlobalDomain, Key: "reply_style", Value: "直接给结论和代码，不要废话",
		Source: SourceUserCorrection, ContextTag: "qa", ObservedAt: base.Add(13 * 24 * time.Hour),
	})
	rendered := store.RenderContextBlock("family_travel")
	if strings.Contains(rendered, "详细科普长文") || !strings.Contains(rendered, "直接给结论和代码") {
		t.Fatalf("user correction must retire old profile, got:\n%s", rendered)
	}
	t.Logf("family_travel 生效画像渲染:\n%s", rendered)

	// 5. 生命周期衰减：100 天无新证据 -> Active 降级为 Weakening（不再默认注入）；200 天 -> Expired
	w, e := store.ApplyDecay(base.Add(115 * 24 * time.Hour))
	if w == 0 || e != 0 {
		t.Fatalf("expected active items to weaken after >90d, got weakened=%d expired=%d", w, e)
	}
	if block := store.RenderContextBlock("family_travel"); block != "" {
		t.Fatalf("weakened profiles should not be injected by default, got:\n%s", block)
	}

	_, e2 := store.ApplyDecay(base.Add(200 * 24 * time.Hour))
	if e2 == 0 {
		t.Fatalf("expected items to expire after >180d")
	}
}
