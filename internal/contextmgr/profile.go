package contextmgr

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// ──────────────────── 1. 五维画像分类 & 来源权威等级 ────────────────────

type ProfileDimension string

const (
	DimGoal       ProfileDimension = "goal"       // 目标画像：长期/阶段想达成什么
	DimCapability ProfileDimension = "capability" // 能力画像：理解深度/技术背景（决定回复详略）
	DimPreference ProfileDimension = "preference" // 偏好画像：喜好与忌口/硬偏好
	DimDecision   ProfileDimension = "decision"   // 决策画像：做选择的核心权重（性价比/品牌/时效）
	DimRelation   ProfileDimension = "relation"   // 关系画像：用户世界里关键人物与关系（同事/家人）
)

type ProfileSource int

const (
	SourceBehaviorInference   ProfileSource = 1 // 行为推断（权重最低，严禁直接当硬事实）
	SourceHistoricalExplicit  ProfileSource = 2 // 历史对话明确表达
	SourceCurrentTurnExplicit ProfileSource = 3 // 当前轮明确表达（优于历史）
	SourceUserCorrection      ProfileSource = 4 // 用户显式纠正（最高优先级）
)

type ProfileLifecycle string

const (
	ProfileCandidate ProfileLifecycle = "candidate" // 候补观测层：刚提取的一时表达，尚未达到稳定度门槛
	ProfileActive    ProfileLifecycle = "active"    // 激活层：4C 稳定度达标或经显式确认，可注入上下文
	ProfileWeakening ProfileLifecycle = "weakening" // 弱化层：长期无新证据（如>90天）或出现相反行为，降权/暂不默认注入
	ProfileExpired   ProfileLifecycle = "expired"   // 过期层：超期淘汰（仅留审计，绝不注入）
)

const GlobalDomain = "global"

// ProfileItem 保存单个用户画像条目的状态。
type ProfileItem struct {
	ID          string           `json:"id"`
	Dimension   ProfileDimension `json:"dimension"`
	Domain      string           `json:"domain"` // "global" 或具体业务域如 "travel" / "code_review"
	Key         string           `json:"key"`    // 语义槽位键，如 "budget_style" / "reply_language"
	Value       string           `json:"value"`
	Source      ProfileSource    `json:"source"`
	Lifecycle   ProfileLifecycle `json:"lifecycle"`
	Confidence  float64          `json:"confidence"` // [0, 1]
	EvidenceCnt int              `json:"evidence_cnt"`
	Contexts    []string         `json:"contexts"` // 出现过的场景标签（用于计算 Cross-Context）
	FirstSeenAt time.Time        `json:"first_seen_at"`
	LastSeenAt  time.Time        `json:"last_seen_at"`
	Version     int              `json:"version"`
}

// FourCWeights 控制 4C 稳定度打分权重，支持线上依据 Bad Case 调权。
type FourCWeights struct {
	Count        float64
	Continuity   float64
	CrossContext float64
	Confirmation float64
}

func DefaultFourCWeights() FourCWeights {
	return FourCWeights{
		Count:        0.20,
		Continuity:   0.25,
		CrossContext: 0.20,
		Confirmation: 0.35,
	}
}

// StabilityScore 按 4C（Count / Continuity / Cross-Context / Confirmation）计算 [0, 1] 稳定度分。
// 核心意义：防止把用户在某一轮随口说的一句话（高 Count 但 Continuity=0, CrossContext=1）误当成长久画像！
func (p *ProfileItem) StabilityScore(w FourCWeights) float64 {
	// 1. Count：出现 3 次即饱和（1.0）
	cCount := math.Min(float64(p.EvidenceCnt)/3.0, 1.0)

	// 2. Continuity：首次与最近一次证据跨度 >= 7 天即饱和（防止单次会话刷屏造假稳定度）
	spanDays := p.LastSeenAt.Sub(p.FirstSeenAt).Hours() / 24.0
	cContinuity := math.Min(math.Max(spanDays, 0)/7.0, 1.0)

	// 3. Cross-Context：跨 >= 2 个独立业务场景出现即饱和
	cCross := math.Min(float64(len(p.Contexts))/2.0, 1.0)

	// 4. Confirmation：来源显式确认程度
	var cConfirm float64
	switch p.Source {
	case SourceUserCorrection:
		cConfirm = 1.0
	case SourceCurrentTurnExplicit:
		cConfirm = 0.85
	case SourceHistoricalExplicit:
		cConfirm = 0.65
	default:
		cConfirm = 0.25
	}

	return w.Count*cCount + w.Continuity*cContinuity + w.CrossContext*cCross + w.Confirmation*cConfirm
}

// ──────────────────── 2. ProfileStore（实时写入 + 离线衰减 + 4级冲突裁决） ────────────────────

type ProfileStore struct {
	mu                sync.RWMutex
	items             map[string]*ProfileItem // key = domain + ":" + key + ":" + value (允许同 key 存不同值做冲突观测)
	weights           FourCWeights
	promoteThreshold  float64       // 候补层晋升为 Active 的 4C 门槛
	weakeningAfter    time.Duration // 超过此时长无新证据 -> Weakening（默认 90 天）
	expireAfter       time.Duration // 超过此时长无新证据 -> Expired（默认 180 天）
}

func NewProfileStore() *ProfileStore {
	return &ProfileStore{
		items:            make(map[string]*ProfileItem),
		weights:          DefaultFourCWeights(),
		promoteThreshold: 0.65,
		weakeningAfter:   90 * 24 * time.Hour,
		expireAfter:      180 * 24 * time.Hour,
	}
}

type ObserveInput struct {
	Dimension  ProfileDimension
	Domain     string // 留空自动归为 GlobalDomain
	Key        string
	Value      string
	Source     ProfileSource
	ContextTag string // 本次观测发生的场景，如 "hotel_booking" / "pr_review"
	ObservedAt time.Time
}

// Observe 记录一条新画像证据（支持实时轻量抽取或离线批处理合并）：
//  1. 相同 (domain, key, value) 自动合并去重、累加 EvidenceCnt 与 Cross-Context；
//  2. 同 (domain, key) 下若出现高权威的相反值（如用户显式纠正），立即将旧值降级弱化/淘汰；
//  3. 仅当 4C 稳定分达标（或用户显式纠正/当前轮强表达）时才晋升为 Active，防“一时兴起”污染长期画像。
func (s *ProfileStore) Observe(in ObserveInput) *ProfileItem {
	s.mu.Lock()
	defer s.mu.Unlock()

	if in.Domain == "" {
		in.Domain = GlobalDomain
	}
	if in.ObservedAt.IsZero() {
		in.ObservedAt = time.Now()
	}

	// 若同 (domain, key) 存在旧的不同值，根据冲突规则对旧值执行弱化或淘汰
	for _, existing := range s.items {
		if existing.Domain != in.Domain || existing.Key != in.Key || existing.Value == in.Value {
			continue
		}
		if existing.Lifecycle == ProfileExpired {
			continue
		}
		if in.Source == SourceUserCorrection {
			// 用户显式纠正：旧画像直接淘汰，绝不继续污染上下文
			existing.Lifecycle = ProfileExpired
			existing.Confidence = 0
		} else if in.Source >= existing.Source {
			// 出现同级或更高级的相反证据：将旧画像打入弱化态并扣减置信度
			existing.Lifecycle = ProfileWeakening
			existing.Confidence = math.Max(existing.Confidence*0.5, 0.1)
		}
	}

	slotID := fmt.Sprintf("%s:%s:%s", in.Domain, in.Key, in.Value)
	item, exists := s.items[slotID]
	if !exists {
		item = &ProfileItem{
			ID:          slotID,
			Dimension:   in.Dimension,
			Domain:      in.Domain,
			Key:         in.Key,
			Value:       in.Value,
			Source:      in.Source,
			Lifecycle:   ProfileCandidate,
			EvidenceCnt: 0,
			FirstSeenAt: in.ObservedAt,
			Version:     1,
		}
		s.items[slotID] = item
	} else {
		item.Version++
		if in.Source > item.Source {
			item.Source = in.Source
		}
	}

	item.EvidenceCnt++
	if in.ObservedAt.After(item.LastSeenAt) {
		item.LastSeenAt = in.ObservedAt
	}
	if in.ContextTag != "" && !slices.Contains(item.Contexts, in.ContextTag) {
		item.Contexts = append(item.Contexts, in.ContextTag)
	}

	score := item.StabilityScore(s.weights)
	item.Confidence = score

	// 晋升判定：用户显式纠正/当前轮强明确表达可直接激活；其余必须跨过 4C 稳定度门槛
	if in.Source == SourceUserCorrection || in.Source == SourceCurrentTurnExplicit || score >= s.promoteThreshold {
		item.Lifecycle = ProfileActive
	} else if item.Lifecycle == ProfileExpired {
		// 过期后重新被观测到，回到候补层重新考察
		item.Lifecycle = ProfileCandidate
	}

	cp := *item
	return &cp
}

// ApplyDecay 模拟离线 T+1 记忆衰减与清理任务：
// 长期无新证据 -> Weakening -> Expired，杜绝画像只增不减、陈旧偏见绑架模型。
func (s *ProfileStore) ApplyDecay(now time.Time) (weakened, expired int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, item := range s.items {
		if item.Lifecycle == ProfileExpired {
			continue
		}
		idle := now.Sub(item.LastSeenAt)
		switch {
		case idle >= s.expireAfter:
			item.Lifecycle = ProfileExpired
			item.Confidence = 0
			expired++
		case idle >= s.weakeningAfter && item.Lifecycle == ProfileActive:
			item.Lifecycle = ProfileWeakening
			item.Confidence = math.Max(item.Confidence*0.5, 0.1)
			weakened++
		}
	}
	return weakened, expired
}

// ResolveEffective 按 4 级冲突仲裁规则，解析某个业务域下每个 Key 最终生效的唯一画像：
//  规则 1：仅采纳 Active 条目（Candidate 不污染、Weakening/Expired 不默认注入）；
//  规则 2：领域画像（targetDomain）严格优先于全局画像（global）；
//  规则 3：同作用域内，按来源权威优先级：用户纠正 > 当前轮明确 > 历史明确 > 行为推断；
//  规则 4：同作用域同来源内，最新证据时间 / 更高 4C 置信度胜出。
func (s *ProfileStore) ResolveEffective(targetDomain string) []ProfileItem {
	s.mu.RLock()
	defer s.mu.RUnlock()

	winners := make(map[string]*ProfileItem) // key -> winning item

	for _, item := range s.items {
		if item.Lifecycle != ProfileActive {
			continue
		}
		if item.Domain != GlobalDomain && item.Domain != targetDomain {
			continue
		}

		cur, exists := winners[item.Key]
		if !exists || beats(item, cur, targetDomain) {
			winners[item.Key] = item
		}
	}

	// 确定性排序（防 Go map 随机遍历导致渲染抖动破坏 KV Cache）
	keys := make([]string, 0, len(winners))
	for k := range winners {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	res := make([]ProfileItem, 0, len(keys))
	for _, k := range keys {
		res = append(res, *winners[k])
	}
	return res
}

func beats(candidate, current *ProfileItem, targetDomain string) bool {
	// 1. 领域画像优先于全局画像
	candIsDomain := targetDomain != "" && targetDomain != GlobalDomain && candidate.Domain == targetDomain
	currIsDomain := targetDomain != "" && targetDomain != GlobalDomain && current.Domain == targetDomain
	if candIsDomain != currIsDomain {
		return candIsDomain
	}
	// 2. 来源权威优先（用户纠正 > 当前轮明确 > 历史明确 > 行为推断）
	if candidate.Source != current.Source {
		return candidate.Source > current.Source
	}
	// 3. 同级最新优先
	if !candidate.LastSeenAt.Equal(current.LastSeenAt) {
		return candidate.LastSeenAt.After(current.LastSeenAt)
	}
	return candidate.Confidence > current.Confidence
}

// RenderContextBlock 将生效的领域画像渲染为高信噪比上下文块，供 Context Window 注入。
func (s *ProfileStore) RenderContextBlock(targetDomain string) string {
	effective := s.ResolveEffective(targetDomain)
	if len(effective) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<user_profile domain=%q>\n", targetDomain)
	for _, it := range effective {
		fmt.Fprintf(&b, "- [%s/%s] %s = %s (conf=%.2f, domain=%s)\n",
			it.Dimension, it.Lifecycle, it.Key, it.Value, it.Confidence, it.Domain)
	}
	b.WriteString("</user_profile>")
	return b.String()
}
