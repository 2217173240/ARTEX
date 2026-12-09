# 同源功能集成（索引入口）

> **Context GC 归档说明**：为避免 142 KB 历史集成日志挤占代理与评审上下文，自 Round 66 起本文件精简为轻量索引入口。

- **活跃机器可读台账（R65+）**：[docs/provenance.tsv](provenance.tsv)（每行一条：`round / date / upstream_repo / upstream_ref / author / license / scope / boundary_note`）。
- **完整历史档案（R01–R66，原始 142 KB 逐轮记录）**：[docs/archive/fork-integrations-r01-r66.md](archive/fork-integrations-r01-r66.md)。
- **架构与产品语义边界**：[docs/contracts/backend-boundaries.md](contracts/backend-boundaries.md) · [docs/contracts/agent-harness.md](contracts/agent-harness.md) · [docs/contracts/web-ui.md](contracts/web-ui.md)。

新增同源适配时，仅向 `docs/provenance.tsv` 追加记录，并在对应子系统的确定性测试与结构不变量中固化边界，不再向本文件堆叠长篇 prose。
