# Agent 工程师面试 Q&A 宝典（口述实战版）

> 按学习模块沉淀，每题均对应 `kx` 仓库中的真实工程实现与踩坑记录。面试时用自己的话按要点展开，切忌死背。

---

## M1 — Agent Loop & Tool Calling

### Q1. 请用 1 分钟讲清楚 ReAct（TAO）循环和 Tool Calling 的底层交互流程？

**口述要点：**
1. **本质**：Agent Loop 本质上是一个**由 LLM 充当决策路由器的 `for` 循环状态机**，每轮走 **Thought（思考）→ Action（行动）→ Observation（观察）** 三个节拍（学术正式名称为 ReAct）。
2. **控制流真相（破除误解）**：LLM 是无状态的文本函数，**永远不会在云端直接调我的业务接口**。Tool Calling 本质是“反转的 RPC 路由”：
   * 客户端每次请求把可用工具的 **JSON Schema 说明书**（类似 Swagger）发给模型；
   * 模型决定调工具时，不回自然语言，而是返回结构化指令（含 `tool_call_id`、工具名、JSON 参数）；
   * **由我们的本地 Go 进程**解析并执行工具（查 DB/调微服务），再把结果封装成一条 **`role: "tool"` 且携带原 `tool_call_id`** 的消息 `append` 回 `messages` 数组，发给模型进入下一轮；
3. **终止条件**：直到模型认为信息足够、不再输出 `tool_calls` 而返回最终文本，或者命中 `maxSteps` / 超时 / 熔断退出循环。

---

### Q2. 业务自动化场景下，工具调用报错（如支付/退款接口 `504 Timeout`）怎么处理？哪些错能自愈，哪些绝不能？

**口述要点（三板斧）：**
1. **错误必须先分类，不能一刀切丢给 LLM 自愈**：
   * **语义/参数类错误**（参数缺失、格式不对、查无此单、只读查询失败）→ 作为 `Observation` 喂回给 LLM，让它修正参数或换策略（Self-healing）。
   * **写操作的状态未知错误**（如 `refund_order` 遇到 `504 Timeout`、连接断开）→ **严禁**只回一句 `"error: timeout"` 让模型盲目重试，否则极易造成重复退款资损。
2. **幂等键（Idempotency Key）绝对不能让 LLM 生成**：
   * 模型重试时可能随机换一个新 UUID 击穿幂等；必须由**框架层/业务层基于确定性业务因子**（如 `refund:{order_id}:{task_id}`）生成。
3. **返回带“行动护栏”的结构化 Observation + 护栏拦截**：
   * 超时后回传明确指令：`"REFUND_STATUS_UNKNOWN: 下游超时，严禁再次调用 refund_order，请先调用 query_refund_status 查询结果或直接转人工"`；
   * 同时对高危写操作在工具中间件层（**Action Guardrails**）做金额/权限拦截，必要时挂起走 Human-in-the-loop 审批。

---

### Q3. 为什么协议里必须有 `tool_call_id`？如果要用 Go 并发执行一轮里的多个工具调用，有哪些工程坑？

**口述要点：**
1. **为什么必须有 `tool_call_id`**（类比 HTTP/2 Stream ID / RPC RequestID）：
   * 支持 **Parallel Tool Calling**（一轮同时下发多个调用，并发执行返回乱序，靠 ID 1:1 绑定防张冠李戴）；
   * 同名工具单轮多次调用消歧（如同时读两个文件）；
   * 主流 API 服务端有严格状态机校验：`assistant` 发出的 N 个 `tool_call_id` 后面**必须不多不少配齐 N 条 `role: "tool"` 消息**，漏一条或重复一条直接 `400 Bad Request`。
2. **Go 并发执行（如 `errgroup` / `WaitGroup`）的 3 个坑**：
   * **防 Data Race + 保序**：绝不在 goroutine 里直接 `append(history, ...)`，而是预分配定长切片 `results := make([]*Message, len(calls))`，每个 goroutine 写独立槽位 `results[i]`，最后统一 `append`（零锁且保序）。
   * **独立 `recover()`**：单个工具 panic 必须拦截转成 `IsError: true` 的工具结果，不能拖垮整个进程。
   * **部分失败不能缺口**：某个工具报错/超时也不能提前 `return` 丢掉其它工具的结果，必须保证每个 `tool_call_id` 都有对应回填。

---

### Q4. 如何防止 Agent 陷入死循环（Loop Guard）？简单的签名计数有什么误杀和绕过风险？

**口述要点：**
1. **基础三道防线**：`maxSteps` 最大步数上限（超限必须明确返回 error，不能静默返回 nil）、`ctx.Err()` 超时取消检查、重复调用熔断 + Token/费用预算上限。
2. **简单 `map[name+args]++` 全局计数的两大漏洞**：
   * **正常业务误杀（False Positive）**：合法轮询状态（如反复查 `get_task_status`），或者读写交替（`read_file -> edit_file -> read_file`）。**改进**：改为统计**连续相同调用**或**连续失败/返回结果无变化**，中间一旦有写操作或新结果就清零。
   * **死循环被绕过（False Negative）**：
     * JSON 参数格式微变（多了空格、key 顺序从 `{"a":1,"b":2}` 变成 `{"b":2,"a":1}`）→ **改进**：先做 **Canonical JSON 规范化**再算签名；
     * 乒乓死循环（`A -> B -> A -> B`）→ **改进**：滑动窗口模式检测 + `maxSteps`/Token 预算兜底。

---

### Q5. 线上多步 Agent 的 Prompt Cache（Prefix KV Cache）命中率几乎为 0%，怎么排查和优化？工具需要动态增删怎么办？

**口述要点：**
1. **底层原理**：Prompt Caching 是 API 产品名，底层就是推理引擎（vLLM/SGLang）的 **Prefix KV Cache 跨请求复用**。它不依赖 Session ID，而是把请求拍平成 `[System Prompt] + [params.Tools] + [messages]` 后，按块计算 **Prefix Hash / Radix Tree** 做精确前缀匹配，网关层配合 **Prefix-Aware Routing** 把相同前缀路由到同一 GPU 节点。
2. **缓存分层铁律**：像写 **Dockerfile** 一样，把变化频率最低的放最前（`System → Tools → 历史 Messages → 最新输入`），且历史保持 **Append-Only（WAL 只追加）**；头部错 1 个字节，因自回归注意力机制，后面几万字缓存全部作废。
3. **客户端打穿缓存的 4 个常见元凶**：
   * `System Prompt` 里塞了精确到秒的 `time.Now()`、随机 `trace_id` 等动态变量 → 移到 `messages` 末尾（日期最多精确到天）；
   * `params.Tools` 顺序不稳定（如 Go 遍历 `map` 随机乱序）→ 按工具名稳定排序；
   * 会话中途动态增删 `params.Tools`；
   * 每轮滑动窗口剔除最老 1 条消息（导致每轮前缀整体偏移）→ 攒到水位线再**一次性批量 Compaction**。
4. **“想动态加载工具又不想炸缓存”的业界解法**：
   * 禁用某工具时**不删头部定义**，靠 **Tool Guardrail 中间件拦截**（或自部署模型用 Token Masking）；
   * 工具太多需按需加载时，头部 `params.Tools` 只放固定元工具，把动态加载的新工具/技能文档（如 **Skills**）作为 `tool` 返回值**追加到 `messages` 尾巴上**，头部一字节不动。

---

### Q6. 为什么企业级 Agent 仍多选无状态 API + 客户端自管历史，而不是全交给厂商有状态 API（如 `previous_response_id`）？Agent 框架怎么写单元测试？

**口述要点：**
1. **无状态客户端自管历史的 4 个核心优势**（注：10 万 token 文本 gzip 后不到 100KB，带宽不是瓶颈）：
   * **多模型容灾防绑定**：某厂商 503/限流时，拿本地 `messages` 毫秒级切到备用模型继续跑；
   * **上下文主权**：可自由做精细 Compaction 压缩、裁剪无用日志、slice 回滚与分支探索；
   * **企业数据合规（ZDR）**：避免业务敏感数据持久化在第三方厂商硬盘；
   * **状态持久化可控**：自己落 Postgres/Redis 做 Checkpointing 与断点续传。
2. **Agent 单元测试 vs Eval 分层**：
   * 把 `LLMProvider` 抽象成接口，单测注入**剧本回放 Mock（Scripted Stub）**，零成本、100% 确定性地验证 Harness 框架逻辑（循环流转、`tool_call_id` 配对、`maxStep` 熔断、死循环拦截、沙箱安全如 `os.OpenRoot` 防路径穿越与软链接逃逸）；
   * 模型自身的决策准确率则交给专门的 **Eval 离线评测集**（M6 专题）。

---

### 附：面试高频关联概念一句话口径

* **Guardrails（护栏）**：套在不确定 LLM 外的确定性卡口，分三层——Input（防注入/PII 脱敏）、Action/Tool（权限/审批/沙箱，Go 里可用类似 Gin/gRPC 的 `ToolMiddleware` 洋葱链实现）、Output（格式/防泄密/幻觉检查）。
* **MDP（马尔可夫决策过程）**：RL 建模框架，可理解为“带随机转移和奖励的状态机”（Context ≈ State，Tool Call ≈ Action）；做业务应用层 Agent 理解该抽象即可，无需死磕贝尔曼方程。
* **形式化验证（TLA+/Lean）的思想迁移**：用确定性的外部 Verifier 约束不确定的 LLM；业务工程中落地为 Schema 强校验、状态机白名单、护栏与单测。
