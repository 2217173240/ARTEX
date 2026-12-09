# CI 历史取消运行取证归档（Round 48）

> 本文件自 `docs/ci.md` 抽离，保留 2026-11-16 针对 Round 48 取消运行的原始取证结论与 MSI 诊断背景；日常 CI 契约请查阅 [docs/ci.md](../ci.md)。

## 取消运行的鉴别原则

先核对对应 run、attempt、job 的 check-run annotations，再结合步骤和时间线区分执行超时、账号取消与 runner 获取失败。[GitHub 官方取消流程](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-cancellation)包含最多五分钟的取消处理期限；job 的开始至结束时间跨度不能直接当作测试耗时，也不能仅凭超过配置上限推断 runner 失联或取消发起者。

## Round 48 四条取消记录核查（2026-11-16）

| 运行 / attempt | Job 与记录跨度 | GitHub annotations 确认的原因 |
| --- | --- | --- |
| [42323457823 / 1](https://github.com/2217173240/ARTEX/actions/runs/42323457823/attempts/1) | Windows x64 `128253468868`，2400 秒 | 超过 35 分钟最大执行时间；没有可用的步骤明细。 |
| [42790693059 / 1](https://github.com/2217173240/ARTEX/actions/runs/42790693059/attempts/1) | Windows x64 `129743500779`，2400 秒 | 超过 35 分钟最大执行时间；九步成功，旧 MSI 复合步骤没有完成记录。 |
| [42797212838 / 1](https://github.com/2217173240/ARTEX/actions/runs/42797212838/attempts/1) | macOS ARM64 `129765738662`，901 秒 | 多次尝试后仍未获取 hosted runner，并有该平台容量不足提示。 |
| [41561573607 / 1](https://github.com/2217173240/ARTEX/actions/runs/41561573607/attempts/1) | Windows x64 `125673527152`，1397 秒 | 运行由账号 `2217173240` 取消；记录不区分人工操作与使用该账号的自动化。 |

两次 40 分钟跨度与超时 annotations 可以同时成立；额外五分钟的具体经过仍需 runner 或调度诊断，不能据此确认挂起机制。`steps: []` 单独只表示没有可用的步骤明细，不能证明 job 从未执行；上表 macOS 的获取失败判断依据是明确的 annotation。约 89 秒后重跑及其成功结果只说明后续运行恢复，不能替代原运行的取消原因证据。

获取归档日志时应跟随 API 重定向并检查最终响应；API 返回重定向不代表底层日志仍然存在。本次四份旧日志的最终响应均为 `404 BlobNotFound`，因此无法进一步定位旧 MSI 复合步骤内部的具体子操作或 runner 状态。保留已获取的 annotations、attempt 时间线与步骤结果，后续通过 PR #58 的 MSI 分阶段时间戳及独立日志继续定位。

## Windows MSI 诊断产物说明

MSI 详细日志保存在 runner 临时目录的 `artex-msi-logs`，以 `diag-<artifact-prefix>-windows-<架构>-msi-logs` 上传并保留一天（前缀 `diag-` 与 `release.yml` 收集的 `pkg-*` 严格隔离）。诊断上传在普通失败后仍会尝试执行；安装前失败时可以没有日志，运行器丢失或强制取消也可能阻止上传。先按阶段定位下载、打包或生命周期操作，再决定是否需要进一步诊断。现有等待方式、35 分钟任务上限以及安装、升级、降级拒绝、架构和数据保留检查均保持原有约束；增加诊断不等同于已确认超时根因或取得性能收益。
