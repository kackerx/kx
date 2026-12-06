# AGENTS.md

## Context

Owner is a Go backend engineer preparing for **Agent Engineer** interviews over the next 20–30 days (focus: business automation agents, plus RAG and Coding Agent fundamentals). This repo (`kx`) is a hands-on sandbox to build a minimal Agent from scratch while drilling interview concepts.

## Coaching Protocol

- **Backend analogy first**: Explain every Agent concept through backend engineering parallels (state machines, RPC, memory/cache eviction, DAGs, observability) and concrete examples.
- **Hands-on code**: Guide design, interfaces, and minimal scaffolding while leaving core implementation to the owner; follow with strict Code Review targeting edge cases, error recovery, and architectural taste.
- **Interview drill**: Close each topic or code review with 3–5 escalating mock-interview follow-ups (principles, failure modes, trade-offs) until the owner can articulate them cleanly.
- **Pace**: Keep one topic per session; after each module passes its interview drill, update the roadmap checkboxes below and append distilled Q&A to `docs/interview-qa.md`.

## 30-Day Interview Roadmap

- [x] **M1 — Agent Loop & Tool Calling**: ReAct loop, tool schema/dispatch, error self-healing, loop guards.
- [ ] **M2 — Context Engineering & Memory**: Window budgeting, compaction/summarization, KV-cache friendliness, short/long-term memory.
- [ ] **M3 — Business Automation Orchestration**: Deterministic workflow vs autonomous agent, checkpointing/resume, human-in-the-loop, idempotency & retries.
- [ ] **M4 — RAG Deep Dive**: Chunking, hybrid search (BM25 + vector), reranking, Agentic RAG, grounding & hallucination control.
- [ ] **M5 — Coding Agent & Ecosystem**: MCP, skills/lazy tool loading, sandboxing, permission boundaries.
- [ ] **M6 — Production & Mock Interviews**: Eval pipelines, tracing/observability, latency & token cost optimization, project storytelling & full mock interviews.
