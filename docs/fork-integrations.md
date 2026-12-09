# 同源功能集成

2026-12-09 核查并适配了以下 10 组同源协议/并发、冷压缩预算、上传栅栏、调度/超时/`wget` CA、前端窄屏与 `third_party/norma` 修复（Round 66，合入同一批次 PR #97；主仓来源均保留 AGPL-3.0 许可证与作者归属：`be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`，与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`；`third_party/norma` 两项来源均为 Apache-2.0 `52e2373e0ab621b7ca99ef3e26bec7eb2e70897c` 独立根仓库）：

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [遗留 MCP SSE `legacyRoundTrip` 随连接关闭中止 #1182（部分）](https://github.com/BaaRai/ARTEX/pull/1182)（作者 `AdrianSantamariaR`） | `mcphttp/client.go` 保留既有的 `NewSSEWithOptions` 握手 `setupCtx`，新增存储 `streamCtx` 并改进 `legacyRoundTrip`：入口先检查 `c.streamDone`、将 `POST` 请求的 `postCtx` 通过 `context.AfterFunc` 绑定到 `c.streamCtx` 使 `Close()` 立即取消在途请求，并在 `<-c.streamDone` 分支优先排空已投递的 `responseCh`（新增 `mcphttp/client_sse_test.go::TestLegacySSECloseUnblocksPendingCall`）。 |
| `davidcristianpetrea/Goliath` [冷压缩输出预算扩容与截断重试 `8a8b2e57`](https://github.com/davidcristianpetrea/Goliath/commit/8a8b2e57)（作者 `David Petrea`） | `agent/compaction.go`（`Compactor.compress`）将 `compactionMaxTokens` 从 `1500` 提高到 `16384`，并在遇到 `max_tokens` 截断或空正文时按双倍预算（`32768`）附加纯文本输出提示重试一次，避免推理模型思考 token 耗尽小预算卡死压缩（扩展 `agent/compaction_thinking_test.go`）。 |
| `gabrielbaez/ARTEX` [任务附件上传按规范 `t.ID` 接入删除栅栏 #6（部分）](https://github.com/gabrielbaez/ARTEX/pull/6)（作者 `gabrielbaez`） | `server/chatupload.go`（`chatUpload`）在 `ResolveTask(id)` 解析成功后改用 `resolved.ID` 调用 `beginTaskOperation`、`decInflight` 与拼装上传目录，防止 `id=active` 别名绕过数字任务 ID 上的删除栅栏或泄漏计数与目录（`PlanQuietMode` 相关片段本仓库不存在，未引入；扩展 `server/task_delete_barrier_test.go`）。 |
| `RuoJi6/ARTEX` [事件触发器统一经 `fireEvent` 更新 `last_fire` #250](https://github.com/RuoJi6/ARTEX/pull/250)（作者 `black-hak`） | `server/scheduler.go` 提取 `fireEvent` 调用 `TouchTriggerFire(tr.ID)` 与 `StartTriggeredRun`，覆盖 `fireIntervals`、`fireFindings`、`fireGoals`、`fireTaskTimeouts`、`fireTaskCreates`、`fireToolCalls` 全部 6 类触发路径并保留既有中文消息（新增 `server/trigger_last_fire_test.go`）。 |
| `RuoJi6/ARTEX` [任务代理环境为 `wget` 注入 `WGETRC` CA 信任配置 #255](https://github.com/RuoJi6/ARTEX/pull/255)（作者 `black-hak`） | `agent/worker.go`（`wgetRCPathFor`、`proxyEnv`）在存在合法且不含 `\r\n\x00` 的真实 MITM CA 文件时生成同级 `wgetrc` 并导出 `WGETRC`，跳过不存在的合成测试路径（新增 `agent/proxy_env_wget_test.go`）。 |
| `RuoJi6/ARTEX` [保留更长的显式 `deadline_at` 并动态刷新运行期截止时间 #260](https://github.com/RuoJi6/ARTEX/pull/260)（作者 `black-hak`） | `db/tasks.go`（`StampFirstRun`）在已有 `deadline_at` 时通过 `GREATEST` 保留更晚截止时间；`server/engine_timeout.go` 新增 `refreshDeadline` 并在 `deadlineCoordinator` 每轮巡检时同步 PostgreSQL 变更（新增 `server/deadline_refresh_test.go`）。 |
| `BaaRai/ARTEX` [浅色模式固定 React Flow `color-scheme` #1146](https://github.com/BaaRai/ARTEX/pull/1146)（作者 `Xyra77`） | `web/src/app/globals.css` 新增 `:root:not(.dark) .react-flow { color-scheme: light; }`，避免深色系统偏好下浅色模式探索图变黑。 |
| `BaaRai/ARTEX` [MCP 卡片窄屏头部换行与 `CardAction` 对齐 #1169](https://github.com/BaaRai/ARTEX/pull/1169) / [#1181](https://github.com/BaaRai/ARTEX/pull/1181)（作者 `P0LESTAR`、`raquel4112002`） | `web/src/app/(main)/system/mcp/page.tsx` 为 `Card` 补充 `min-w-0`、标题徽章区 `flex-wrap` 并通过 `CardAction` 固定开关与删除按钮，保留既有的 `s.enabled && s.approved` 与 `DeleteConfirmation` 授权确认语义。 |
| `BaaRai/ARTEX` [漏洞详情页右栏窄屏响应与换行修复 #1187](https://github.com/BaaRai/ARTEX/pull/1187) 与 `fiestorra/ARTEX` [#1](https://github.com/fiestorra/ARTEX/pull/1)（作者 `sresarehumantoo`、`fiestorra`） | `web/src/app/(main)/function/findings/detail/page.tsx` 为概览网格补充 `grid-cols-1`、右栏卡片补充 `min-w-0`、`FieldRow` 在窄屏改为纵向堆叠，并为漏洞类别和资产/任务标签添加 `[overflow-wrap:anywhere]` 与 `max-w-full sm:max-w-[16rem]`。 |
| `IMRNES/Norma` [`loop.toolCtx` 并发读写互斥保护 `ab72477c`](https://github.com/IMRNES/Norma/commit/ab72477c)（作者 `BaaRai`） | `third_party/norma/harness/query.go` 与 `streaming.go` 新增 `toolCtxMu sync.RWMutex` 及 `setToolCtx` / `getToolCtx`，消除工具超期进入收尾阶段时的 `toolCtx` 数据竞争。 |
| `zfdx123/Norma` [会话通知按退出码区分完成/失败 `5f31fed5`](https://github.com/zfdx123/Norma/commit/5f31fed5)（作者 `zfdx123`） | `third_party/norma/tool/shell_session.go` 提取 `sessionNoteStatus` 与 `monitorExitNote` 同步覆盖 `dispatchWaiter` 与 `monitorWaiter` 非零退出码上报 `TaskFailed`（新增 `shell_session_note_test.go`）。 |

同轮结构化演进（Route 1）修复了 PR #97 在 `macos-15-intel` 暴露的 `selfupdate/stage.go`（`download`）取消后遇到正常 `EOF` 未优先返回 `ctx.Err()` 的竞态缺陷（扩展 `selfupdate/stage_security_test.go::TestDownloadCanceledCleanEOFReturnsCanceled`），重构 `web/src/app/(main)/system/mcp/page.tsx` 移除包裹开关与复选框的外层 `role="button"` 并将键盘编辑触发收口到标题 `<button>`（消除 `target-size` 失分，使 Lighthouse 无障碍从 `97` 提升至 `100/100`），并在 `server/structural_invariants_test.go` 新增 `TestChatUploadUsesResolvedTaskID`、`TestSchedulerCallsStartTriggeredRunOnlyViaFireEvent` 与 `TestSelfupdateDownloadChecksContextAfterCopy`，在 `web/src/lib/modern-web-fixes.test.mjs` 固化了 React Flow 浅色配色、MCP 卡片 `CardAction` 与非嵌套交互约束及漏洞详情窄屏约束。同批核查的 `RuoJi6/ARTEX` `#251`（会阻塞异步 `reporter` 启用前或禁用时的目标判定）、`#256`（`SetFindingReportVersionByNodeID` 兜底行 ID 会绕过 `server/orchestration.go` 基于 `FindingIDByNodeID` 的病例范围与写入权限校验）、`#257`（`server/task_control.go::resumeAdmissionMode` 已处理未拆解重载，`HasAnyIntent` 会卡死零意图人工完结任务）与 `aacc1on/Norma` `fa89934a`（清空 `!thinking` 下的 `ReasoningContent` 会破坏 `TestContinuityPublicSendPaths` 及未显式配置 `ThinkingType` 的原生思考模型延续性）经核对当前产品语义与现有测试契约后均明确暂缓。

2026-12-08 核查并适配了以下 8 项网络/数据库规范化、流量 Blob 指针保护、模型配额故障转移、通知渲染安全、测试稳定性、依赖升级与窄屏抽屉修复（Round 65，来源均与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，根 `LICENSE` 对象均为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e` AGPL-3.0：`BaaRai/ARTEX` PR `#1130`、`#1126`、`#1124`、`#1101`、`#1113`［部分］、`#1046`、`#1093`，以及 `mkilijanek/ARTEX` PR `#201`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [资产 IP 规范化存储与 C 段计算 #1130](https://github.com/BaaRai/ARTEX/pull/1130)（作者 `chaitanya0305`） | `db/assets.go` 新增 `canonicalAssetIP` 并在 `UpsertIP`、`UpsertHTTPService`、`UpsertOtherService`、`UpsertEndpoint` 中将 `req.IP` 归一为小写压缩 IPv6 或 IPv4 映射地址对应的点分十进制 IPv4；`calcCSegment` 改用 `ip.To4()` 字节切片生成 `/24`，避免 `::ffff:10.1.2.3` 或大小写差异造成重复资产或 `::cidr` 转换失败（新增 `db/asset_ip_canonical_test.go`）。 |
| `BaaRai/ARTEX` [任务作用域网络规范化存储 #1126](https://github.com/BaaRai/ARTEX/pull/1126)（作者 `chaitanya0305`） | `db/task_scope.go` 更新 `ipToHostCIDR` 统一输出 `v4.String() + "/32"` / `p.String() + "/128"`，并在 `addScopeInternal` 中将 `ts.Net` 存为 `ipnet.String()`，确保带主机位的 CIDR（如 `192.168.1.10/24`）与 `::ffff:` 映射地址与 PostgreSQL `::cidr` 校验一致（新增 `db/task_scope_net_canonical_test.go`）。 |
| `BaaRai/ARTEX` [`traffic_get` 裁剪预览时保留 `@blob` 指针 #1124](https://github.com/BaaRai/ARTEX/pull/1124)（作者 `chaitanya0305`） | `traffic/traffic.go` 新增 `blobPointerRe` 与 `clipRaw`，`traffic_get` 对请求和响应均改用 `clipRaw`；遇到尾部溢出指针 `\n…[truncated] @blob sha256:<hash> (len=...)` 时使用 `truncateUTF8([]byte(preview), max)` 安全截断前缀并保留完整指针供 `traffic_blob` 续读（新增 `traffic/traffic_get_blob_test.go`）。 |
| `BaaRai/ARTEX` [识别 `"quota has been exhausted"` 触发任务级故障转移 #1101](https://github.com/BaaRai/ARTEX/pull/1101)（作者 `xz-dev`） | `agent/provider.go`（`IsQuotaExhaustedMessage`）补充 `"quota has been exhausted"` 标记并同步扩展 `agent/provider_quota_test.go` 正负样本（保留普通冷却/限流排除语义）。 |
| `BaaRai/ARTEX` [通知严重度标签空值省略与 Markdown 注入防护 #1113（部分）](https://github.com/BaaRai/ARTEX/pull/1113)（作者 `AdrianSantamariaR`） | `notify/notify.go` 保留 ARTEX 中文严重度标签体系，补充 `"info"` → `"⚪ 信息"`、`strings.TrimSpace`、`severityOrder`、`withSeverity` 与 `withSeverityEscaped`；在 `notify/markdown.go`（`markdownTitle`、`markdownBatchIntro`、`writeItem`）、`notify/feishu.go`、`notify/html.go`、`notify/telegram.go`（含 `telegramBriefLine` 对 `info` 映射）统一采用安全拼装与富文本转义，避免空严重度渲染 `[] name` 及未知自由文本注入链接（新增 `notify/severity_label_test.go`；令牌桶退还部分已由 `server/notifier.go` `refundTokens` 覆盖，未重复引入）。 |
| `mkilijanek/ARTEX` [清理 `TestMgmtAPI` 后台循环以消除 `TestNotifyStatusChangeDelivery` 竞态 #201](https://github.com/mkilijanek/ARTEX/pull/201)（作者 `mkilijanek`） | `server/mgmt_test.go` 改用可取消 `context.WithCancel` 并注册 `t.Cleanup` 关闭 `Manager` 与取消上下文；`server/notify_api_test.go`（`TestNotifyStatusChangeDelivery`）在 10 秒窗口内轮询断言投递结果。 |
| `BaaRai/ARTEX` [Go 依赖安全与驱动升级 #1046](https://github.com/BaaRai/ARTEX/pull/1046)（作者 `Xyra77`） | 根 `go.mod` 与保留模块 `third_party/norma/go.mod`、`third_party/go-mitmproxy/go.mod` 升级并对齐 `brotli v1.3.0`、`golang-jwt/jwt/v5 v5.4.0`、`pgx/v5 v5.13.0`、`klauspost/compress v1.20.5`、`miekg/dns v1.1.74`、`x/crypto v0.60.0`、`x/net v0.63.0`、`x/sys v0.50.0`、`x/text v0.44.0`。 |
| `BaaRai/ARTEX` [修复系统设置抽屉窄屏宽度挤压 #1093](https://github.com/BaaRai/ARTEX/pull/1093)（作者 `renaesop`） | `web/src/app/(main)/system/tools/page.tsx`、`llm/page.tsx` 与 `agents/page.tsx` 将 `SheetContent` 宽度收口为 `w-full!` 搭配 `sm:max-w-lg!` / `sm:max-w-xl!` / `sm:max-w-2xl!`，移除 `sm:min-w-[420px]!` / `sm:min-w-[480px]!` 与固定 `vw` 约束。 |

同轮结构化演进（Route 1）修复 `.github/workflows/cache-cleanup.yml` 自 12-04 起因多余 `cache-mode: none` 引发的 `startup_failure`，并在 `scripts/test_ci_helpers.py` 新增 `test_cache_cleanup_workflow_invariants`；在 `server/structural_invariants_test.go` 新增 `TestAssetAndScopeStoreCanonicalNetworks`、`TestNotifyRenderersUseWithSeverityHelper` 与 `TestTrafficGetPreservesSpilledBlobPointer`；在 `web/src/lib/modern-web-fixes.test.mjs` 固化系统抽屉窄屏宽度不变量。

2026-12-07 核查并适配了以下 5 组 MCP 协议完备性、脚本执行隔离、内置拦截覆盖与前端流式渲染性能改进（Round 64，来源均保留 AGPL-3.0 许可证与作者归属：`mkilijanek/ARTEX` PR `#184`、`#185`，`BaaRai/ARTEX` PR `#1044`、`#1063`，`Elysia20220909/artex-JP-plus` PR `#316`，以及 `steveopen1/artex-ld` `9b5e0aa2`；`mkilijanek/ARTEX` 与 `BaaRai/ARTEX` 与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，`Elysia20220909/artex-JP-plus` 与 `steveopen1/artex-ld` 为独立根仓库，四者根 `LICENSE` 对象均为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `mkilijanek/ARTEX` [远端 MCP `tools/list` 有界分页 #184](https://github.com/mkilijanek/ARTEX/pull/184)（`475369ae`，作者 `mkilijanek`） | `mcphttp/client.go` 的 `Client.Tools` 跟踪 `nextCursor` 分页抓取全量工具目录，施加 `maxToolPages=100`、`maxToolEntries=5000`、`maxCursorBytes=4096` 与 `listBudget()` 总预算上限，拒绝重复/非字符串游标、无名工具与跨页重名工具，并在任意页失败时全量失败以保留既有完整缓存快照（新增 `mcphttp/paging_test.go`）。 |
| `mkilijanek/ARTEX` [结构化 MCP 工具结果、`outputSchema` 校验与入参护栏 #185](https://github.com/mkilijanek/ARTEX/pull/185)（`4835859f`，作者 `mkilijanek`） | 新增 `mcphttp/result.go` 并统一 `Client.wrap`、`Client.Call` 与新增 `Client.CallResult`：调用前通过 `outboundArguments` 拒绝非对象/畸形/超 4 MiB 入参（空与 `null` 归一为 `{}`）；保留多文本块换行边界、`structuredContent` 与非文本块显式标记（禁止抓取 `resource_link` URI），并复用 `norma/tool.ValidateInput` 校验 `outputSchema`（拒绝外部 `$ref` 与超 1 MiB 载荷）；保持 ScopeSentry `Call` 既有纯文本拼接契约不变（新增 `mcphttp/result_test.go`）。 |
| `BaaRai/ARTEX` [自定义 Python 工具安全路径隔离 #1044](https://github.com/BaaRai/ARTEX/pull/1044)（`697f92e4`，作者 `Sinfinal`） | `server/customtool.go`（`execPython`）通过缓存探测 `pythonSupportsSafePathFlag` 在 Python 3.11+ 上传递 `-P`，并在 `sessionEnv` 之后强制追加 `PYTHONSAFEPATH=1`；同步更新 `server/customtool_process_windows.go` 从尾参读取脚本并保留前导参数且在 `safe_path` 启用时不覆写 `sys.path[0]`，阻止 Agent 在工作区或 `.tools/` 放置 `json.py` 等文件劫持标准库导入（同步更新 `server/customtool_test.go` 与 `server/customtool_python_lifecycle_test.go`）。 |
| `BaaRai/ARTEX` [拓宽 6 条内置 `deny` 规则等价命令拼写 #1063](https://github.com/BaaRai/ARTEX/pull/1063)（`abbbe186`，作者 `BaaRai`） | `db/db.go` 更新 `killAllProcessesPattern`（覆盖 `-KILL`/`-SIGKILL`/`-s KILL`/`--signal=KILL`）、`flushFirewallPattern`（支持 `-t nat`/`-w 5` 等选项后接 `-F`/`--flush`）、`curlDeletePattern`（支持 `--request=DELETE` 与 `-sX DELETE` 短选项簇，排除小写 `-x` 代理）、`pythonHTTPDeletePattern`（覆盖 `.request("DELETE", ...)`）、`jsDeleteMethodPattern`（覆盖 JSON 转义 `method=\"DELETE\"`）及 `destructiveSystemCommandsPattern` 磁盘重定向运算符（保留既有 `/dev/disk` 与 `wipefs`/`blkdiscard` 覆盖），并新增 `seedDefaultInterceptRulesV5` 原位升级未修改旧规则而不覆盖用户自定义规则（扩展 `db/intercept_seed_test.go`）。 |
| `Elysia20220909/artex-JP-plus` [SSE 帧批处理、增量分组与虚拟滚动 #316](https://github.com/Elysia20220909/artex-JP-plus/pull/316)（`c5446f61`，作者 `Elysia20220909`）与 `steveopen1/artex-ld` [漏洞摘要换行防溢出 `9b5e0aa2`](https://github.com/steveopen1/artex-ld/commit/9b5e0aa2)（作者 `ALKAID`） | 新增 `web/src/lib/transcript-groups.ts`（`updateGroupedSteps` 增量尾追加、`createFrameBatcher` 帧合并、无依赖高度缓存 `computeVirtualWindow`），在 `web/src/app/(main)/function/tasks/detail/_tabs/sessions-tab.tsx` 批处理 SSE 事件并在 `web/src/components/transcript.tsx` 结合 `React.memo` 与 `VirtualRow` 虚拟化长会话渲染（保留既有 `useI18n()` 与 `sseUrl` 语义）；在 `web/src/app/(main)/function/findings/detail/page.tsx` 为左栏与摘要段落补充 `min-w-0` 与 `[overflow-wrap:anywhere]`（新增 `web/src/lib/transcript-groups.test.mjs`）。 |

同轮结构化演进（Route 1）在 `server/structural_invariants_test.go` 新增 `TestExecPythonSetsSafePath`（Go AST 强制 `execPython` 配置 `PYTHONSAFEPATH=1` 与 `-P` 探测）与 `TestWindowsPythonBootstrapPreservesSafePath`（守卫 Windows `pythonCombinedOutput` 保留前导参数及 `safe_path`），并在 `web/src/lib/transcript-groups.test.mjs` 固化增量分组等价性、SSE 帧批处理与虚拟窗口不变量。

2026-12-06 核查并适配了以下 5 组安全边界、协议严格性、UTF-8 词法解析与 API 语义修复（Round 63，来源均保留 AGPL-3.0 许可证与作者归属：`Elysia20220909/artex-JP-plus` PR `#285`、`#239`、`#286`、`#287`，`mkilijanek/ARTEX` PR `#183` 与 `BaaRai/ARTEX` PR `#1003`；`BaaRai/ARTEX` 与 `mkilijanek/ARTEX` 与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，`Elysia20220909/artex-JP-plus` 为独立根仓库，三者根 `LICENSE` 对象均为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `Elysia20220909/artex-JP-plus` [资产检索 DSL UTF-8 字符边界词法与上限保护 #285](https://github.com/Elysia20220909/artex-JP-plus/pull/285)（`85a11409`，作者 `Elysia20220909`） | `db/asset_dsl.go` 的 `tokenize`、`tryParseFieldExpr` 与 `readToken` 改用 `utf8.DecodeRuneInString` 按完整 UTF-8 rune 判断空白与推进字节偏移，修复尾部字节为 `0x85`/`0xA0` 的中日韩字符（如 `加速`、`入口`、`ホーム`、`だ`）被单字节 `unicode.IsSpace(rune(s[i]))` 截断的问题；补充未闭合双引号报错、`\"`/`\\` 转义、仅未加引号的 `AND`/`OR` 作为逻辑运算符，以及 `dslMaxLeaves = 256` 叶子节点上限（新增 `db/asset_dsl_utf8_test.go`）。 |
| `Elysia20220909/artex-JP-plus` [HTTP 工具与网页搜索代理保存/探测校验 #239](https://github.com/Elysia20220909/artex-JP-plus/pull/239)（`843349bd`，作者 `Elysia20220909`） | `server/customtool.go`（`validateHTTPToolExec`）在创建/更新 `http` 自定义工具时使用 `traffic.ValidateProxyURL` 校验显式 `proxy` 且不回显凭据；`server/manager.go`（`SetWebSearch`、`WebSearchOpts`）与 `server/server.go`（`PUT /api/settings`、`POST /api/settings/web-search/test`）在保存和探测入口拒绝畸形代理 URL，并在遇到不可解析的历史存储代理时 fail-closed 禁用网页搜索，避免底层客户端静默退回直连（新增 `server/proxy_no_direct_test.go`）。 |
| `Elysia20220909/artex-JP-plus` [MCP SSE endpoint userinfo 拦截 #286](https://github.com/Elysia20220909/artex-JP-plus/pull/286)（`aecf4c09`，作者 `Elysia20220909`）与 `mkilijanek/ARTEX` [JSON-RPC 2.0 信封与协议头优先级校验 #183](https://github.com/mkilijanek/ARTEX/pull/183)（`29e8c0a4`，作者 `mkilijanek`） | `mcphttp/client.go` 的 `readSSEEndpoint` 拒绝 base 或公告 endpoint 携带 `userinfo`/opaque/非 `http(s)` 协议；在 `NewSSEWithOptions`、`transportRoundTrip`、`legacyRoundTrip` 与 `Close` 均先施加自定义头再设置/清理协议头（`Content-Type`、`Accept`、`Mcp-Session-Id`、`MCP-Protocol-Version`）；新增 `decodeRPCResponse` 强制校验 `"jsonrpc":"2.0"` 与 `result`/`error` 互斥，并在旧版 SSE 监听循环中对携带匹配 `id` 的畸形信封立即返回错误而非悬挂至超时（扩展 `mcphttp/protocol_test.go`）。 |
| `BaaRai/ARTEX` [从 `AllDomainTools` 排除覆盖度专用工具 #1003](https://github.com/BaaRai/ARTEX/pull/1003)（`2ed4e786`，作者 `ege-arhan`） | `agent/tools_insert.go`（`AllDomainTools`）跳过 `coverageOnlyTools` 集合，防止仅用于静态覆盖率注入的工具泄漏进通用领域工具注册表（新增 `agent/coverage_inject_test.go`）。 |
| `Elysia20220909/artex-JP-plus` [任务拦截规则切换未命中返回 404 #287（部分）](https://github.com/Elysia20220909/artex-JP-plus/pull/287)（`d14fb95e`，作者 `Elysia20220909`） | `db/task_intercept.go`（`ToggleTaskInterceptRule`）在 `RowsAffected() == 0` 时返回 `sql.ErrNoRows`，`server/task_intercept.go`（`taskInterceptToggleRule`）映射为 HTTP `404` 而非误报 `200 ok`；刻意保留 ARTEX 既有的 `intercept.GetEnabledTools` 损坏 JSON fail-closed 错误返回语义，未采用来源回退默认表的片段（新增 `db/task_intercept_toggle_test.go` 与服务端路由回归测试）。 |

同轮结构化演进（Route 1）在 `server/structural_invariants_test.go` 新增 `TestAssetDSLUsesUTF8RuneDecoding`（Go AST 禁止 `db/asset_dsl.go` 对单字节调用 `unicode.IsSpace(rune(...))` 并要求使用 `utf8.DecodeRuneInString`）与 `TestProxySaveAndTestPathsValidateURL`（Go AST 强制 `validateHTTPToolExec`、`SetWebSearch` 与 `testWebSearch` 均调用 `traffic.ValidateProxyURL`），并在 `agent/coverage_inject_test.go` 锁定 `AllDomainTools()` 不得重新包含 `coverageOnlyTools`。

2026-12-05 核查并适配了以下 7 组安全防护、供应链引脚与可靠性改进（Round 62，来源均保留 AGPL-3.0 许可证与作者归属：`BaaRai/ARTEX` PR `#961`、`#959`、`#957`、`#979`、`#988`、`#954`、`#986` 及 `failsafe-security/artex` PR `#28`；均与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，根 `LICENSE` 对象 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [Markdown 图片同源渲染与 CSP 限制 #961](https://github.com/BaaRai/ARTEX/pull/961)（作者 `BaaRai`） | 在 `web/src/lib/markdown-url.ts` 实现 `sameOriginImageSrc`（仅允许同源规范化 `/api/` 与 `/uploads/` 路径，阻断协议相对路径、反斜杠、凭据及编码分隔符）与 `httpHref`，并在 `web/src/components/markdown.tsx` 将外源图片降级为带 `ImageOff` 图标的可点击 `rel="noopener noreferrer"` 链接/标签（保留既有 `MWG-H4` 锚点关系属性）；`server/server.go` 为控制台响应头补充 `img-src 'self' data: blob:`（同步更新 `server/webui_headers_test.go`、`web/src/lib/markdown-url.test.mjs` 与 `modern-web-fixes.test.mjs`）。 |
| `BaaRai/ARTEX` [LLM 配置保存与运行时 URL/SSRF 护栏 #959](https://github.com/BaaRai/ARTEX/pull/959)（作者 `BaaRai`） | `server/server_mgmt.go` 新增 `guardModelConfig` 并复用既有 `safeLLMTestTransport`，在 `pgSaveProfile`、`setLLM` 保存入口与 `applyLLM`、`installProfileProvider` 运行时构造路径统一执行端点/代理 URL 校验及拨号期 `httpsecurity.NewSafeTransport` 控制（配合 `agent/provider.go` 既有的 `httpsecurity.SameOriginRedirect`）；保留 ARTEX 既有的显式回环本地模型（`localhost`/`127.0.0.1`/`::1`）许可语义，同时拦截云元数据、链路本地、NAT64、未指定/组播地址与非回环域名的 DNS 重绑定回环访问。 |
| `BaaRai/ARTEX` [`GET /api/traffic` 全局代理凭据脱敏 #957](https://github.com/BaaRai/ARTEX/pull/957)（作者 `BaaRai`） | `server/server.go`（`getTraffic`）在关闭流量录制时改用 `proxyWithoutCredentials(s.m.GlobalProxy())` 剥离 URL `userinfo`（不可解析时回落空串），防止明文口令随看板接口暴露，同时保留 `GET /api/settings` 既有编辑回显契约及无凭据代理主机展示；`traffic.ValidateProxyURL` 错误文本脱敏已由先期轮次覆盖。 |
| `BaaRai/ARTEX` [`global_proxy` 启动加载 fail-closed 与日志脱敏 #979](https://github.com/BaaRai/ARTEX/pull/979)（作者 `Henglie`） | `server/manager.go` 提取 `globalProxyReader` 与 `loadGlobalProxy`，在 `NewManager` 启动监听器前读取 `global_proxy`，遇到数据库读取错误直接 fail-closed 返回错误而非静默回退直连；`SetUpstreamProxy` 失败警告改用 `proxyWithoutCredentials(m.globalProxy)` 脱敏输出并移除原始 `err`。 |
| `BaaRai/ARTEX` [升级 Playwright 镜像与 Skill 引脚修复 CVE-2026-125350 #988](https://github.com/BaaRai/ARTEX/pull/988)（作者 `BaaRai`） | `Dockerfile` 改用 `ARG PLAYWRIGHT_MCP_VERSION=0.0.86`、`PLAYWRIGHT_CLI_VERSION=0.1.25`、`PLAYWRIGHT_VERSION=1.65.1`（捆绑 Chromium 159 >= 157.0.8103.50）；同步将 `skills/playwright-cli/SKILL.md` 与 `references/test-generation.md` 锁定至相同精确版本（移除 `npm init playwright@latest`）。 |
| `BaaRai/ARTEX` [`fuzzy_ip`/CIDR 与带 zone IPv6 URL 主机规范化 #954](https://github.com/BaaRai/ARTEX/pull/954)（作者 `BaaRai`） | `db/asset_intercept_match.go` 在 `fuzzy_ip` 匹配中规范化完整 IP 规则并同时匹配原始串与 `CanonicalInterceptIP(ip)`（保留 `10.0.` 等前缀子串语义），并在 `cidr` 匹配及 `Asset.interceptCandidates`、`agent/tools_insert.go`（`assetInterceptCandidates`）统一改用 `CanonicalInterceptIP` 识别带 zone 的 IPv6 字面量（如 `http://[fe80::1%25eth0]/`）。 |
| `BaaRai/ARTEX` [#986](https://github.com/BaaRai/ARTEX/pull/986) 与 `failsafe-security/artex` [远端 MCP `Host` 头覆盖修复 #28](https://github.com/failsafe-security/artex/pull/28)（作者 `P4wnda`） | `mcphttp/client.go` 提取 `applyHeaders(req, headers)`，在 `Host`（大小写无关）出现时直接赋值给 `req.Host` 而非被 Go `net/http` 忽略的 `req.Header.Set("Host", ...)`，统一覆盖 `NewSSEWithOptions`、`Close`、`transportRoundTrip` 与 `legacyRoundTrip`。 |

同轮结构化演进（Route 1）在 `server/structural_invariants_test.go` 新增 `TestLLMRuntimePathsUseSafeTransport`（Go AST 守卫 `server/` 中所有 `NewProvider` / `NewProviderWithRequestLimiter` 生产调用经由 `guardModelConfig`），新增 `server/playwright_pins_test.go`（校验 `Dockerfile` Playwright 版本下限与 `skills/**/*.md` 引脚完全一致），并在 `web/src/lib/markdown-url.test.mjs` 与 `modern-web-fixes.test.mjs` 固化 Markdown 外源图片拦截与 CSP 门禁。

2026-12-04 核查并适配了以下 7 组安全防护、可靠性与 UI 交互改进（Round 61，来源均保留 AGPL-3.0 许可证与作者归属：`BaaRai/ARTEX` PR `#939`、`#944`、`#938`、`#918`、`#896`、`#886`、`#882` 及 `callacat/ARTEX` `aebddf06`；均与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，根 `LICENSE` 对象 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [任务归档 `os.OpenRoot` 与 TOCTOU 防护 #939](https://github.com/BaaRai/ARTEX/pull/939)（作者 `BaaRai`） | `server.writeTaskArchivePackage` 改用 `os.OpenRoot(payloadDir)` 配合支持非 UTF-8 文件名的 `walkTaskArchiveRoot` 遍历与打开，打开后核对 `opened.Mode().IsRegular() && os.SameFile(info, opened)` 阻断打包期间目录/文件被替换为符号链接的 TOCTOU 越界读取，同时保留既有符号链接与特殊文件跳过逻辑。 |
| `BaaRai/ARTEX` [HTTP 自定义工具固定 Origin 校验 #944](https://github.com/BaaRai/ARTEX/pull/944)（作者 `BaaRai`） | `server/customtool.go` 新增 `httpToolHasSecrets`、`validateHTTPToolExec`、`httpToolSecretOrigin`、`fixedHTTPOrigin`、`canonicalOrigin` 与 `secretOriginRedirectCheck`，要求携带非空 `headers` 或 `body` 的 `http` 自定义工具在创建/更新/执行路径（含 `server/platform_tools.go` 的 `create_custom_tool` / `update_custom_tool`）使用字面量协议/主机/端口，渲染后保持同一 Origin 且拒绝跨源重定向（在既有 `httpsecurity.SameOriginRedirect` 上叠加锁定初始配置 Origin）。 |
| `BaaRai/ARTEX` [统一 Norma 会话构造与禁用无 Bash 后台工具 #938](https://github.com/BaaRai/ARTEX/pull/938)（作者 `BaaRai`） | 新增 `agent/session.go` 的 `newSession(opts)` 与 `hasBashTool`，统一收敛 `agent/capture.go`、`chat.go`、`mainagent.go`、`worker.go` 的会话创建：将 `nil` 工具列表归一为空切片（防 Norma 安装非受控默认工具），并在无 `Bash` 工具的会话（如目标拆解 `DecomposeGoals` 与无工具编排会话）强制 `DisableBackgroundTasks: true` 以免通过 `Monitor` 获得宿主机 shell；保留 `server/assembly.go` 既有的工具目录读取 fail-closed 语义（未采用来源的降级放行片段），并新增 `TestNoDirectNormaSessions` 禁止绕过 `newSession`。 |
| `BaaRai/ARTEX` [内容/安全策略拒绝健康中性故障转移 #918](https://github.com/BaaRai/ARTEX/pull/918)（`6e4c6e7d`，作者 `NeuraMax`）与 `callacat/ARTEX` [网关 HTTP 422 瞬时故障转移 `aebddf06`](https://github.com/callacat/ARTEX/commit/aebddf06)（作者 `callacat`） | `llmpool.shouldFailover` 对携带明确拒绝码（`cyber_policy`、`content_policy_violation`、`invalid_prompt`、`content_filter`）的 HTTP 400 与网关 `422`（如 `invalid_model_error`）启用故障转移，同时排除仅含 `safety_identifier`/`safety_settings` 的请求结构错误；`llmpool.Pool.Stream`/`Complete` 与 `server/task_llm.go` 均通过 `llmpool.IsContentPolicyRefusal` 保持内容策略拒绝对单配置熔断器健康度中性（既不累计失败也不清零旧故障），`422` 按瞬时故障计入软熔断。 |
| `BaaRai/ARTEX` [Telegram 通知不可信字段单行化 #896](https://github.com/BaaRai/ARTEX/pull/896)（`f4ce2669`，作者 `thecorporatetractor`） | `notify/telegram.go` 对 `it.VulnClass`、`assetLine(...)` 以及汇总条目 `telegramBatchLine` 统一应用 `OneLine(..., 0)`，防止漏洞类型、标题或资产中的换行符在 Telegram 消息中伪造额外字段行或汇总条目。 |
| `BaaRai/ARTEX` [发现资产树 IPv6 端口标签格式化 #886](https://github.com/BaaRai/ARTEX/pull/886)（作者 `thecorporatetractor`） | `db/finding_assets.go` 的 `(*assetRow).label` 剥离既有方括号后改用 `net.JoinHostPort(host, strconv.Itoa(port))`，与 `config/config.go` 和 `server/dto.go` 一致正确包裹 IPv6 地址。 |
| `BaaRai/ARTEX` [统一遮罩点击关闭守卫与 Combobox 兼容 #882](https://github.com/BaaRai/ARTEX/pull/882)（作者 `AdrianSantamariaR`） | `web/src/lib/utils.ts` 将 `DialogContent` 与 `SheetContent` 重复的 `onInteractOutside` 逻辑收口为共享 `preventDismissUnlessOverlayClick`，补充 `[data-slot='combobox-content'][data-open]` 检测并将 `[aria-expanded='true'][data-state='open']` 限定为 `[aria-haspopup]:not([aria-haspopup='dialog'])`，避免抽屉自身触发器或侧边栏折叠组阻断遮罩关闭；新增 `web/src/lib/utils.test.mjs` 并更新 `modern-web-fixes.test.mjs`。 |

同轮结构化演进（Route 1）在 `server/server_mgmt.go` 将 `decode(w, r, v)` 统一收口至 `http.MaxBytesReader` 有界解码（默认 4 MiB），为 `server/` 中全部 `json.NewDecoder(r.Body)` 入口与 `server/schedules.go` 补齐 `http.MaxBytesReader` 上限；在 `server/structural_invariants_test.go` 新增 `TestServerJSONDecodeBoundsBody` 与 `TestDecodeBoundsOversizedJSONBody`，并将 `TestSQLRowsCheckedForErr` 由硬编码 5 个目录升级为动态扫描根模块全部 Go 源码包（覆盖 `evidence` 等包），配合 `agent.TestNoDirectNormaSessions` 固化会话创建边界。

2026-12-03 核查并适配了以下 7 组安全防护、正确性与可靠性改进（Round 60，来源均保留 AGPL-3.0 许可证与作者归属：`BaaRai/ARTEX` PR `#831`/`#782`、`#829`、`#853`、`#834`/`#845`、`#788`、`#857`、`#837`/`#776` 及 `seanlinmt/ARTEX` `54b0632d`；均与本仓库共享共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，根 `LICENSE` 对象 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [畸形域名拦截规则校验 #831](https://github.com/BaaRai/ARTEX/pull/831)（`20f923cf`，作者 `BaaRai`）与 [`domain_suffix` 标签边界规则 #782](https://github.com/BaaRai/ARTEX/pull/782)（`33c24bbc`，作者 `IamLugus`） | `db/asset_intercept_match.go` 新增 `CanonicalInterceptDomain`、`DomainSuffixPattern`、`ValidInterceptDomain`、`ValidDomainSuffixPattern` 与 `ValidFuzzyDomainPattern`，在全局与任务规则接口（`server/asset_intercept.go`、`server/task_intercept.go`）拒绝空白/控制字符、空标签（含连续点与多余尾点 `example.com..`）、单标签、IP 字面量/全数字末段、通配符/URL 字符（`*`/`/`/`:`）及无效 IDNA/punycode，同时保持目标匹配的宽容性；`db/schema.sql` 幂等放宽 `asset_intercept_rules` 与 `task_intercept_rules` 的 `kind` CHECK 约束，前端（`web/src/lib/types.ts`、`assets/page.tsx`、`overview-tab.tsx`、`asset-intercept-rules-editor.tsx` 与中文键控 `en.json`）同步支持 `domain_suffix`。 |
| `BaaRai/ARTEX` [会话 JWT `iss`/`aud` 声明校验 #829](https://github.com/BaaRai/ARTEX/pull/829)（`e38f58d4`，作者 `thecorporatetractor`） | `server.signJWT` 签发令牌时写入 `iss: "artex"` 与 `aud: ["artex-api"]`，`server.parseSessionJWT` / `verifyJWT` / `verifyAdminJWT` 在出现非空 `iss`/`aud` 时校验取值，同时保留旧令牌在过期前的平滑兼容（`HS256` 签名方法锁定已在先期轮次覆盖）。 |
| `BaaRai/ARTEX` [任务报告排除已处置误报/重复/忽略漏洞 #853](https://github.com/BaaRai/ARTEX/pull/853)（作者 `chaitanya0305`） | `db.IsExcludedTriageStatus` 统一判定 `false_positive`/`duplicate`/`ignored`；`server.getReport` 通过 `FindingMetaByNodeID` 读取 `findings.status`（因 `SetFindingStatusTx` 仅更新 `findings` 表而不回写 `exploration_nodes.payload`）并传入 `report.Input.FindingStatuses`，在摘要计数与明细中排除已处置无效漏洞；严重度排序继续与 `db/findings.go` 精确小写语义及 `TestExportSeverityOrder` 保持一致，未引入 `#855` 大小写折叠片段。 |
| `BaaRai/ARTEX` [IPv6 主机端口括号格式化 #834](https://github.com/BaaRai/ARTEX/pull/834) / [#845](https://github.com/BaaRai/ARTEX/pull/845)（作者 `hakarrr`） | `config.Database.buildDSN` 与 `server.assetLabel` 统一改用 `net.JoinHostPort`（`buildDSN` 预先剥离人工输入的方括号），避免 IPv6 字面量拼接端口后产生非法 authority/标签。 |
| `BaaRai/ARTEX` [更新 OpenAI Responses 默认模型 #788](https://github.com/BaaRai/ARTEX/pull/788)（`7455d7f7`，作者 `leninworld`） | `agent/provider.go` 将 `openai-responses` 未显式指定模型时的默认值由 `gpt-5`（将于 2026-12-11 下线）切换为 `gpt-6.2-sol`，保留环境变量与配置中的显式模型覆盖。 |
| `BaaRai/ARTEX` [任务复活后重触发超时回调 #857](https://github.com/BaaRai/ARTEX/pull/857)（作者 `chaitanya0305`）与 `seanlinmt/ARTEX` [`dev.sh` 信号与退出码修复 `54b0632d`](https://github.com/seanlinmt/ARTEX/commit/54b0632d)（作者 `seanlinmt`） | `server.Scheduler.newTaskTimeouts` 每次重建当前超时集合并裁剪已恢复运行的任务，使其再次超时时可重新触发 `on_task_timeout`；`dev.sh` 在 `cleanup` 中先屏蔽 `TERM`/`INT` 再 `kill 0` 防止递归信号崩溃，并采用兼容 macOS Bash 3.2 与 Linux 的子进程轮询退出码传播（未引入仅支持 Bash 4.3+ 的 `wait -n`）。 |
| `BaaRai/ARTEX` [Compose 日志轮转 #837](https://github.com/BaaRai/ARTEX/pull/837)（`f962c254`，作者 `Haniubub`）与 [`web/package.json` `prepare` 路径修复 #776](https://github.com/BaaRai/ARTEX/pull/776)（`de633984`，作者 `amshivang`） | `docker-compose.yml` 为 `postgres` 与 `artex` 服务配置 `json-file` 日志轮转（`max-size: 10m`、`max-file: 3`）；`web/package.json` 将 `prepare` 修正为 `cd .. && husky web/.husky` 以从仓库根目录挂载钩子。 |

同轮结构化演进（Route 1）将 `notify` 的出网 SSRF 校验统一收口到共享 `internal/httpsecurity.CheckDialAddress`（补齐 Azure WireServer `168.63.129.16`、阿里云 `100.100.100.200`、AWS IPv6 `fd00:ec2::254` 与 NAT64 拦截，并确保 `ARTEX_NOTIFY_ALLOW_LOCAL=1` 仅放行环回而不放行云元数据），并在 `server/structural_invariants_test.go` 与 `scripts/test_ci_helpers.py` 中固化了 `notify` SSRF 委托、JWT `WithValidMethods`、CodeQL 文档路径对齐、`package-timings.json` 全包覆盖以及 `dev.sh` 信号安全检查。

2026-12-01 核查并适配了以下 8 项安全防护、稳定性与性能优化改进（Round 58，来源均保留原始许可证与作者归属：`BaaRai/ARTEX` PR `#696`/`#701`/`#706`、`RuoJi6/ARTEX` PR `#210`、`200210xsb/artex-full` `4ecf7e0c`/`c0d9ceba`、`rllvusgnzm98/ARTEX` `230d720e` 与 `lin9527ya/Norma` `53e2c5f9`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [LLM 路由改向重填密钥、MCP 本地开关收紧与日志转义 #696](https://github.com/BaaRai/ARTEX/pull/696)（AGPL-3.0，作者 `BaaRai`，共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`） | `server.pgSaveProfile` 与 `server.setLLM` 在留空 `api_key` 更新已有配置时校验 `sameLLMKeyEndpoint`，格式、`base_url` 或 `proxy` 变化未重填密钥时拒绝保存并返回 HTTP 400；`mcphttp.checkDialAddress` 将 `ARTEX_MCP_ALLOW_LOCAL=1` 收紧为仅放行非回环主机名下的回环地址并增补 Azure WireServer `168.63.129.16`，继续拦截云元数据、链路本地、组播、未指定与 NAT64；`server.logMCPFailure` 统一使用 `%q` 引用远程 MCP 错误正文防止 CR/LF 日志注入。ARTEX 有意保留 HttpOnly `artex_token` Cookie 兼容层，未采纳来源移除 Cookie 会话的片段。 |
| `200210xsb/artex-full` [`taskListMetrics` `latest_activity` 索引对齐 `4ecf7e0c`](https://github.com/200210xsb/artex-full/commit/4ecf7e0c)（AGPL-3.0，作者 `200210xsb`） | `db.DB.taskListMetrics` 将 `latest_activity` `LATERAL` 子查询由 `ORDER BY created_at DESC LIMIT 1` 改为 `ORDER BY id DESC LIMIT 1`，直接命中 `idx_act_since(exploration_id, id)` 反向索引扫描。 |
| `RuoJi6/ARTEX` [意图终态代数栅栏与持久补偿日志 #210](https://github.com/RuoJi6/ARTEX/pull/210)（AGPL-3.0，作者 `0xchems`，独立根仓库） | `db/schema.sql` 幂等新增 `exploration_nodes.run_generation`；`db.BeginIntentRun` 与 `db.SettleIntent` 为意图认领与终态落库建立代数栅栏；`server/intent_settlement.go` 写入 `.intent-settlements/<id>-<gen>.json` 持久日志并在启动恢复期（`Engine.recovering` 栅栏）先完成重放再重置残留 `running` 意图，同时保持本仓库既有 `workerConfigMu` / `deleteMu` / `runtimeMu` 锁序与 `terminalCancelled` 终态语义。 |
| `200210xsb/artex-full` [冷压缩分块预算与失败冷却 `c0d9ceba`](https://github.com/200210xsb/artex-full/commit/c0d9ceba)（AGPL-3.0，作者 `200210xsb`） | `agent/compaction.go` 对单节点摘要按 UTF-8 rune 边界截断（`maxNodeSummaryChars=2000`），在 `foldBlock` 与 `major` 两条路径均按输入字符预算（`maxCompactionInputChars=600000`）切分超大连通块，并对失败块施加 30 分钟冷却，避免超大块反复重试打满上下文与内存。 |
| `lin9527ya/Norma` [`WebFetch` 动态代理解析与 `socks5h://` 映射 `53e2c5f9`](https://github.com/lin9527ya/Norma/commit/53e2c5f9)（Apache-2.0，作者 `lin9527ya`，基于 `Autumn-27/norma` `320ae329`） | `third_party/norma/tool/webfetch.go` 与 `agentcore/agentcore.go` 新增 `ProxyFunc`（有界 8 客户端缓存，淘汰时关闭空闲连接）及 `parseFetchProxyURL`（`socks5h://` 映射为 `socks5://`），保留本仓库既有无效代理 fail-closed 拦截。 |
| `BaaRai/ARTEX` [操作约束范围与禁止边界澄清 #701](https://github.com/BaaRai/ARTEX/pull/701)（AGPL-3.0，作者 `renaesop`，共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`） | `agent.constraintBlock` 明确普通 `allow` 条款仅为额外许可而非完整靶标白名单，禁止规则绑定真实目标与操作（不得通过别名/CNAME、源站 IP、Host/SNI、跳转、代理或换用工具绕过平台授权拒绝），并覆盖 `Planner` 与 `Worker` 真实请求装配测试。 |
| `rllvusgnzm98/ARTEX` [延迟工具摘要描述渲染 `230d720e`](https://github.com/rllvusgnzm98/ARTEX/commit/230d720e)（AGPL-3.0，作者 `rllvusgnzm98`） | `agent.RenderDeferredBlock`、`server.hostTools` 与 `server.wireAgentAugment` 将工具描述（单条按 UTF-8 截断至 160 runes）以 `name — desc` 形式渲染进 `<available-deferred-tools>` 与按需揭示块，同时保留本仓库既有的全系统提示缓存边界。 |
| `BaaRai/ARTEX` [目标拆解系统提示缓存边界 #706](https://github.com/BaaRai/ARTEX/pull/706)（AGPL-3.0，作者 `jedrzejsieracki`，共同祖先 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`） | `agent.DecomposeGoalsWithProvider` 显式设置 `DynamicBoundary: 1`，使多轮目标拆解复用静态系统提示缓存（`agent/deferred.go` 的系统提示缓存边界已由先前轮次覆盖）。 |

2026-11-30 核查并适配了以下 6 项安全防护、正确性与性能修复（Round 57，来源均采用 AGPL-3.0：`BaaRai/ARTEX` PR `#682`/`#631`/`#661`、`#606`/`#695`、`#672`/`#610`/`#647`，以及 `RuoJi6/ARTEX` PR `#193`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| `BaaRai/ARTEX` [远端 MCP 拨号 SSRF 防护 #682](https://github.com/BaaRai/ARTEX/pull/682) / [#631](https://github.com/BaaRai/ARTEX/pull/631)（AGPL-3.0） | `mcphttp/ssrf.go` 与 `mcphttp/client.go` 为 Streamable HTTP 与遗留 SSE 传输统一挂载 `net.Dialer.Control` 拨号校验，阻断云元数据（`169.254.169.254`、`100.100.100.200`、`fd00:ec2::254`）、链路本地、组播、未指定与 NAT64 地址（含 `netip.Addr.Unmap()` 映射 IPv4）；仅当配置的 MCP URL 主机本身显式为 `localhost` 或回环字面量（或设置 `ARTEX_MCP_ALLOW_LOCAL=1`）时放行回环，阻止非回环域名的 DNS 重绑定回环访问。 |
| `BaaRai/ARTEX` [已存 LLM 密钥代理绑定 #682](https://github.com/BaaRai/ARTEX/pull/682) / [#661](https://github.com/BaaRai/ARTEX/pull/661)（AGPL-3.0） | `server.sameLLMKeyEndpoint` 在原有格式族与基础 URL 校验之外同步比对规范化后的 `Proxy`（大小写、默认端口 `80`/`443`/`1080`、保留 userinfo/host/port，无效代理 URL 拒绝复用），避免修改出口代理路由时把已存 API Key 漏发往新代理。 |
| `BaaRai/ARTEX` [`traffic_get` 压缩文本响应解码 #606](https://github.com/BaaRai/ARTEX/pull/606) / [#695](https://github.com/BaaRai/ARTEX/pull/695)（AGPL-3.0） | `traffic.Traffic.decodedResponse` 为 `traffic_get` 对单层 `gzip`/`x-gzip`/`deflate`/`br` 非二进制响应执行有界解码（上限 2 MiB），先检查 `Content-Encoding` 与 `Content-Type`（`!isBinaryBody(ct, nil)`）再读取溢写 `@blob sha256:` 文件；保持 `Traffic.Get` 原始线上传输字节与二进制/未压缩响应不变。 |
| `BaaRai/ARTEX` [池窗口过滤计入 `MaxTokens` #672](https://github.com/BaaRai/ARTEX/pull/672) / [#610](https://github.com/BaaRai/ARTEX/pull/610)（AGPL-3.0） | `llmpool.estimateTokens` 将正向 `req.MaxTokens` 计入估算总 token，使上下文窗口仅容得下输入提示却容不下输出上限的成员提前跳过并故障转移，而非触发不可重试的 HTTP 400。 |
| `RuoJi6/ARTEX` [审批分页有界计数 #193](https://github.com/RuoJi6/ARTEX/pull/193)（AGPL-3.0） | `db.DB.listInterceptsPage` 保持原有返回签名与 JSON 契约，改用 `LIMIT size+1` 探测 `hasMore` 并在无需查询时直接得出精确总数；其余情形先执行 `LIMIT 10001` 有界子查询计数，超出上限后回落到 `pg_stat_get_live_tuples` / `reltuples` 估算并钳位至不低于 `offset + len(rows)`。 |
| `BaaRai/ARTEX` [流量详情返回 `id` 与 `ts` #672](https://github.com/BaaRai/ARTEX/pull/672) / [#647](https://github.com/BaaRai/ARTEX/pull/647)（AGPL-3.0） | `traffic.Traffic.GetWithMeta` 在同一次 `exchanges` 查询中顺带读取 `ts`，`GET /api/traffic/exchange` 在保留 `req`、`resp` 的同时附加返回 `id` 与 `ts`。 |

2026-11-27 核查并适配了以下 16 项安全防护、可靠性与检索修复（对应 18 个上游 PR：17 个来自 `BaaRai/ARTEX`，1 个来自 `RuoJi6/ARTEX`）。

| 来源 | 本仓库的实现与适配边界 |
|---|---|
| Phantom-IN [连接测试禁工具 #538](https://github.com/BaaRai/ARTEX/pull/538)（`b66ddd17719614e0dd53d4c77703f4f87fab6672`）与 BaaRai [连接测试拒工具调用 #588](https://github.com/BaaRai/ARTEX/pull/588)（`1f558d8681be3f55cfcd2e296e21af2fcfbe570a`） | `agent.TestConnection` 显式传入空工具切片并设置 `DisableBackgroundTasks: true`，通过只读观察包装器识别流式/非流式工具调用或 `tool_calls`/`tool_use` 停止原因并判测试失败。 |
| RuoJi6 [OpenCode Go 用量耗尽识别 #201](https://github.com/RuoJi6/ARTEX/pull/201)（`48ae0ef22ece2e8b3308cc19806c0c0e53246619`） | `agent.IsQuotaExhaustedMessage` 补充 OpenCode Go 及账号/套餐用量窗口耗尽特征，触发任务级配置链自动轮换；保留普通 429/RPM/TPM 限流与 401/403/5xx 排除规则。 |
| gabrimarch3 [连接测试透传 max_tokens_field #573](https://github.com/BaaRai/ARTEX/pull/573)（`3df678cbfcf6c41fe44ca2ef7a90c61df8ff982d`） | `POST /api/llm/test` 读取并归一化 `max_tokens_field`（表单省略时回落已存 profile，仅 `openai` + `max_completion_tokens` 保留），同步更新前端模型配置页测试请求。 |
| Coff0xc [Agent 列表分页上限 #557](https://github.com/BaaRai/ARTEX/pull/557)（`17e368729efa71ebc0645ee54fc2bf1b5bb741ad`） | `list_worker_traces`、`list_assets` 与 `list_untested_assets` 统一将单页大小钳制在 100 以内，并限制页码与偏移量，避免模型入参直接作为切片容量或无界 SQL 分页。 |
| BaaRai [压缩思考参数与过期提示降级 #587](https://github.com/BaaRai/ARTEX/pull/587)（`478bdcae820daf1dbc44e39348b024385aac4cd0`） | `Compactor.compress` 不再硬编码 `Thinking: "disabled"`，收到 `between_tools` 400 错误时自动改用 `between_tools` 重试一次，保留既有截断/空正文校验；`report_finding` 将 `evidence_hint_id: 0` 视为缺省，过期或非本任务提示 ID 优雅降级并附说明，不再丢弃漏洞。 |
| Coff0xc [遗留 MCP SSE 行长上限 #559](https://github.com/BaaRai/ARTEX/pull/559)（`7c7dcc5d93b191560a2eeb33f7a6c09c6a233787`） | `mcphttp` 统一采用 8 MiB RPC 上限，`readSSEEndpoint` 与 `readLegacySSE` 改为有界按行读取，防止对端不发换行导致内存无界增长。 |
| Coff0xc [自定义工具模板单次替换 #562](https://github.com/BaaRai/ARTEX/pull/562)（`aadd77ff2d0e2f40739a8b0bd70c8e19a3496fd2`） | `server.renderTemplate` 改为单次前向扫描替换，参数值内的 `{other}` 不再被二次展开，未知占位符保持原样；未引入上游无关的流量异步索引改动。 |
| Coff0xc [批量资产入库请求体上限 #558](https://github.com/BaaRai/ARTEX/pull/558)（`702859525242f8b02917103b9db02764db1e6a00`） | `POST /api/assets` 在访问数据库前施加 32 MiB `MaxBytesReader` 上限，超限返回 HTTP 413。 |
| chaitanya0305 [Telegram 汇总转义预算 #561](https://github.com/BaaRai/ARTEX/pull/561)（`9448419c6d840456b8acebc0f1d780e91afe56ba`） | `notify.telegramHTML` 按 HTML 转义并带换行的实际输出文本计量打包预算，防止含 `<`/`&` 的漏洞被截断却记为已送达；保留既有隐私简报模式。 |
| thejesh23 [SMTP 邮件头与注入防护 #508](https://github.com/BaaRai/ARTEX/pull/508)（`2d39964bac5a7741fae5897cc506b26ac842dbfc`） | `notify/email.go` 拒绝 `from`/`to` 中的 CR/LF 换行符，用 `net/mail` 校验并提取裸信封发件人地址，补齐 RFC 5322 `Date` 与唯一 `Message-ID` 头。 |
| chaitanya0305 [报告按任务统计资产 #572](https://github.com/BaaRai/ARTEX/pull/572)（`1fceeb3479d82db2a01b05024f67fda2f6419fa0`） | `GET /api/report` 改用 `CountsByTypeForTask(taskID)`，只统计当前任务资产而非全库总数。 |
| thejesh23 [乱序任务超时触发 #507](https://github.com/BaaRai/ARTEX/pull/507)（`6ec01e007e0e4e896b3fa51f3f53c169bcc0e58d`） | `db.TimedOutTasks` 与 `server.Scheduler` 将 `on_task_timeout` 由单调任务 ID 水位改为持久化已触发集合 `fired_timeouts`，避免后创建任务先超时后漏触旧任务。 |
| zombrax1 [数据库查询 `rows.Err()` 检查 #539](https://github.com/BaaRai/ARTEX/pull/539)（`6d7b83a93e5dec89ea0542451b7b99f49bbb673b`） | 在 `db/logs.go`（2 处）和 `db/task_archives.go`（3 处，含本地检出的 `archiveAssetMetadata`）补全 `rows.Err()` 检查，防止流中断错误被静默吞掉。 |
| chaitanya0305 [资产 DSL `!=` 空值语义 #568](https://github.com/BaaRai/ARTEX/pull/568)（`c9116e393855b5d0b8724438a7951e2b6d767d16`） | `db/asset_dsl.go` 修复 `task_id!=N`/`company_id!=N`（并拒绝不支持的比较符），数值与字符串 `!=` 分别改用 `IS DISTINCT FROM` 和 `(col IS NULL OR col NOT ILIKE ...)` 以保留缺省字段资产。 |
| Coff0xc [流量保留目录删除保护 #556](https://github.com/BaaRai/ARTEX/pull/556)（`e47776f1afc51aa8757c45cdcda069415604064f`） | `traffic.Traffic.hostTreePath` 拒绝 `_index`、`_blobs`、`_ca`、`_delete_staging` 及越界路径，仅删除索引行而不触碰存储内部目录。 |
| chaitanya0305 [默认端口检索 #564](https://github.com/BaaRai/ARTEX/pull/564)（`d3b2dc7eb057fa74dc19e2cb266d136ab3bc4a1c`）与 [压缩正文解码索引 #566](https://github.com/BaaRai/ARTEX/pull/566)（`c1a8025aaf7444ad2f3dee1d7a5e008a0595e149`） | `traffic.query` 为 `:80`/`:443` 同步匹配省略默认端口的 `http`/`ws`/`https`/`wss` URL；`traffic/encoding.go` 在写锁前对单层 `gzip`/`deflate`/`br` 非二进制正文有界解码并写入全文索引，保留原始线上传输字节不变（直接引用已有 `github.com/andybalholm/brotli`）。 |

17 个 `BaaRai/ARTEX` PR 来源与本仓库共同祖先为 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，根 `LICENSE` 对象为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`（AGPL-3.0）；`RuoJi6/ARTEX` 为独立根仓库（沿用同一模块路径，根 `LICENSE` 对象同为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`），按当前架构独立适配。同轮核查的 `BaaRai/ARTEX` `#582`（DSN 脱敏）、`#481`（目标 URL 尾部标点）、`#303`（覆盖度开关读失败降级）、`RuoJi6/ARTEX` `#200`（归档跳过 Unix socket）与 `jiwoochris/artex-global` `#78`（子进程凭据隔离）均已在现有实现中覆盖；`BaaRai/ARTEX` `#570`（公司范围扩展标记）与 `#599`（`agent/fact_input.go`）对应子系统本仓库未引入，因此未采用。

2026-11-25 采用了三项面向操作员的功能。

| 来源 | 本仓库的实现 |
|---|---|
| jackybabes 的[会话导航 #482](https://github.com/BaaRai/ARTEX/pull/482)，`527e2f2eecff646adeefe1289812b87df2acc0b8` | 返回聊天页时，按当前登录状态和可访问会话列表恢复同标签页上次查看的会话。记忆只含 ID；显式链接和正在编辑的新草稿优先。 |
| YunzhouLi-hub（李云周）的 [Neon 预设 #401](https://github.com/BaaRai/ARTEX/pull/401)，`84c77021c481011b4e35860e1f3641d806962b95` | Neon 接入现有主题菜单、浅深模式及偏好保存。配色沿用来源 CSS，选项由本仓库的预设生成器生成。 |
| chevyphillip 的[通知来源标识 #68](https://github.com/jiwoochris/artex-global/pull/68)，`bd1ad0976922b7c58192d2202b8e8b1ee5dbc161` | 借鉴用编号辨识记录的需求，独立实现可选的 Telegram 隐私简报。操作员可按渠道限制外发字段，实时和汇总消息共用该选择。详见[通知投递说明](notifications.md)。 |

两个 BaaRai 来源与本 fork 的共同祖先是 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`，jiwoochris 来源的共同祖先是 `d0033724a63aefbbcc1ed022b0faf4dc4a1fce51`。三处固定提交均含 AGPL-3.0 根许可证 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`；前端同时保留原有 `web/LICENSE`。

2026-11-24 核查并适配了以下 BaaRai/ARTEX 的安全改进。

| 来源 | 在本仓库的采用范围 |
|---|---|
| Coff0xc，[改密限流 #343](https://github.com/BaaRai/ARTEX/pull/343)，`389825a6` | 管理员通过会话认证后，再按真实连接来源和会话摘要限制旧密码尝试。 |
| Protonmatter，[会话撤销 #301](https://github.com/BaaRai/ARTEX/pull/301)，`95bd9c24` | 四个 SSE 入口定期使用数据库中的当前凭据重验订阅。普通 HTTP 请求继续使用已有的密码哈希绑定。 |
| Coff0xc，[日志订阅 #458](https://github.com/BaaRai/ARTEX/pull/458)，`9a8f3665` | 日志广播与移除订阅共用同一把锁，保持非阻塞发送，取消订阅时可以安全关闭通道。 |
| Coff0xc，[连接测试日志 #493](https://github.com/BaaRai/ARTEX/pull/493)，`cdced668` | 连接测试只捕获各次 HTTP 状态和读取字节数。日志保留端点 origin，模型名称按单行转义。 |

以上四个来源提交采用 AGPL-3.0，LICENSE 对象为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`，与本 fork 的共同祖先为 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`。

依赖更新参考了 ldevbr 的 [#415](https://github.com/BaaRai/ARTEX/pull/415)（`3feeb37a`）和 BaaRai 的 [#518](https://github.com/BaaRai/ARTEX/pull/518)（`375b4913`）。版本按本项目的 Go 模块图和 Go 漏洞数据库选择，根模块与保留的代理模块同步更新。Python 基础镜像的固定与每周刷新参考了 YunzhouLi-hub 的 [#397](https://github.com/BaaRai/ARTEX/pull/397)（`39ae2562`）和 BaaRai 的 [#511](https://github.com/BaaRai/ARTEX/pull/511)（`fde08775`）。[容器镜像维护说明](container-image-pins.md)

工作区文件保护参考了 BaaRai 的 [#387](https://github.com/BaaRai/ARTEX/pull/387)（`73ab430c`），保留本 fork 的 `os.Root` 和合法工作区别名。Coff0xc 的 [#352](https://github.com/BaaRai/ARTEX/pull/352)（`bf6feefb`）与 [#353](https://github.com/BaaRai/ARTEX/pull/353)（`16b04cfb`）用于核查会话分页和查询解析器的资源上限。会话增量读取通过游标保留后续页，任务停止后页面继续读取剩余消息。资产过滤表达式在分词前检查字节数，在解析时检查括号深度。

2026-11-24 适配 [BaaRai/ARTEX PR #340](https://github.com/BaaRai/ARTEX/pull/340)（Coff0xc，head `fde809dd0ca5cd6eca452a7a0a1e9b929bac7f4b`）的 CSV 公式防护与 [PR #445](https://github.com/BaaRai/ARTEX/pull/445)（Dr. Mohammed Lubbad / mlubbad，head `da23d7df473b976a3144f68c071c213b2ba15893`）的导出文件名身份保留。两份固定来源的 LICENSE blob 均为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`（AGPL-3.0），与本仓库的 merge-base 均为 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`。CSV 在实际文本输出点为公式候选及前导制表、换行、NUL 控制添加单引号，检查前导空白和不可见控制后面的公式符号，并保留全角公式前缀的原始可读字符；普通文本、数字列及完整十进制数字文本保持原有语义。继续使用 encoding/csv 处理分隔符与引号。Markdown 文件名保留 120 字节基本名预算和有效 UTF-8，为原 finding ID 后缀（`__7.md`）预留字节，统一 case 沿用真实 ID 前缀（`case_42_`），正常短文件名保持兼容；危险双向控制符被删除，国际字符及组合符保持可读。未采用来源删除全部组合符的处理。合成文本回归在原实现上失败；report race 与真实 ZIP 序列化回归通过，未在办公软件执行内容。全角符号按 [OWASP CSV Injection](https://community.owasp.org/attacks/CSV_Injection) 的地区及应用差异说明处理，未宣称验证了特定办公软件或保存后重开行为。

2026-11-24 根据 Coff0xc 的 [PostgreSQL 连接串脱敏修复](https://github.com/BaaRai/ARTEX/commit/7d28638980ce5d7494856386c258b80760aa7bcd) 核查了数据库启动报错。ARTEX 的日志省略整个连接串，避免关键字参数、转义值和 URL 查询参数泄露密码。数据库连接错误显示失败阶段和原因类别，调用方仍可通过 Go 的 `errors.Is` 和 `errors.As` 判断取消、超时与驱动错误。回归测试使用合成凭据及实际 pgx 解析器。来源采用 AGPL-3.0，与本仓库的共同祖先为 `ad9f14f140eb240d635c896aceb39ef40af4b2dd`。

2026-11-19 适配三项同源改进，基线 `fad1557ea004ee4b84abd7032f1c4bda88d446d2`：

| 来源与归属 | 本 fork 的适配 |
| --- | --- |
| [jiwoochris/artex-global PR #72](https://github.com/jiwoochris/artex-global/pull/72)，head [`f8a58b35`](https://github.com/jiwoochris/artex-global/commit/f8a58b35694ede4d43f85a1bd3044d72bada890c)，作者 **iMumd**，AGPL-3.0（根仓库），base `133f3cf9`，PR 未合并 | 只思考不行动的空转 run 不再标 done：新增 `ReasonUnproductiveNoop` 终态与 reasonHint 词条；worker 统计 session 内全部 `tool_use`，对「自然完成且零工具零正文」的 run 以中文强制执行指令有界重跑（2 次），仍空转则按 `unproductive_noop` 返回，引擎将其标 `exhausted` 供规划者换方向。**关键适配**：本 fork 的 captureRunSession（`146e560` 起）已把该形态改写为 `ReasonModelError + 哨兵错误`，故提取哨兵 `errNoUsableOutput` 供双形态判定（自然完成形 + 改写形），真实模型错误不误判；分类为非产出时清掉哨兵错误以免引擎先落 blocked。测试补哨兵两例，共 10 例表驱动。 |
| [BaaRai/ARTEX PR #349](https://github.com/BaaRai/ARTEX/pull/349)，head [`23f95611`](https://github.com/BaaRai/ARTEX/commit/23f95611c1450b0197ec216a211edfac062f6d95)（fork anqorithm/ARTEX，AGPL-3.0），base `d89cf781`，作者 **anqorithm**，PR 未合并 | 控制台响应统一补 `Content-Security-Policy: frame-ancestors 'self'`、`X-Frame-Options: SAMEORIGIN`、`Referrer-Policy: same-origin`，防跨源嵌套与引用泄露；外层仍走本 fork 的 `requireBasicAuth`。测试按本 fork 路由现实断言：no-embed 构建下 webui 为 404 stub 只断言头；`/api/health` 免 JWT/Basic，断言不带这三个头。 |
| [200210xsb/artex-full · `dda1b8aa`](https://github.com/200210xsb/artex-full/commit/dda1b8aa7c332a063ee0841ff4dd48b3a41bd95a)，作者 **200210xsb**，精确提交许可证 AGPL-3.0（独立导入根，无共同 Git 祖先可证） | seed() 在 LLM 网关守卫后新增 never-target 检查：回环/链路本地（含云元数据 169.254.169.254）/组播/未指定地址拒绝作为渗透目标建资产；私有网段刻意不算（内网测试是正常场景）。来源声称的具体事故编号（其仓库 task 529）无法在本 fork 核实，措辞改为「可能发生」。 |

同轮核对的不采纳项（证据存档于 round52 监测记录）：BaaRai #350（egress Retry-After 溢出——本 fork 无 egress Governor 子系统）、#348（私密报告指引——本 fork SECURITY.md 已含等价且更完整的指引）、#346（土耳其语翻译层——本 fork i18n 为 zh→en 字典结构，不适用）、#292（systemd 部署文档——BaaRai 发行结构专属）、#285/#318/#319（S3 加密归档/远端任务归档——新增 AWS SDK 依赖链与产品面，作为产品范围候选暂缓）、200210xsb `6c0a085d`（MCP 出网走任务出口——依赖其按槽位出口与 python MCP server 架构，本 fork 无对应物）、RuoJi6 issue #169（使用咨询）。BaaRai #252 已被上游合并、#257 被上游关闭，均不影响本 fork 已有的 PR #67 适配。本地 `go test -race -count=1 ./agent/... ./server/...` 隔离库全绿；全仓 `./...` 下 db 包的多包并发共享库死锁为环境性（main 上同样复现且更重，db 单独跑全绿）。

2026-11-18 从 bradleyXIE 的 [RuoJi6/ARTEX PR #164](https://github.com/RuoJi6/ARTEX/pull/164)（精确 head `369f21f89fdb4aebc94b4271bcb2fb3792ad9380`，LICENSE blob `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`、AGPL-3.0）发现默认 Opus 4.8 的请求兼容缺口。按照 [Anthropic 官方迁移说明](https://platform.claude.com/docs/en/models/opus-5-5/migration-guide)，在 Norma 的 Anthropic 实际序列化边界，对精确 `claude-opus-4-7`、`claude-opus-4-8` 省略不受支持的 `temperature`；流式和非流式共用该路径。独立适配保留原调用参数、思考开关、强度与预算，112 项实际序列化组合回归先失败后通过，嵌套模块 llm race 回归通过。账本的标准化请求保留调用参数，`RawRequest` 由既有 HTTP capture 记录实际发送报文。来源的模型版本推断、provider 包装和自动移除显式 `disabled` 未采用；其他模型的思考兼容仍需按明确能力处理。来源 PR base `6997a4661921395072290becc50380db8dacb04e` 不在本 fork 历史中，本次未复制其历史或包装实现。详细边界见 [Norma 补丁记录](../third_party/norma/PATCHES.md)；此次未调用外部模型，未验证供应商实际响应。

2026-11-18 借鉴 [BaaRai/ARTEX PR #311](https://github.com/BaaRai/ARTEX/pull/311) 的意图摘要数据封装（merge [`729f935a`](https://github.com/BaaRai/ARTEX/commit/729f935a21948a7296fbff3b59c39cd90f7d1dea)，原始 head `9777163bbfaef3edeac06c84d1bcccca0ec90f2a`，作者 **BaaRai**，固定提交 LICENSE blob 为 `be3f7b28e564e7dd05eaf59d64adba1a4065ac0e`、AGPL-3.0）。经名单外的 patrickbp fork 取得相同不可变提交与实际 diff；来源与本 fork 均包含初始祖先 `0ef8561411dd1757e41ba3c45d1436e1fd3774f1`，未整体合并来源历史。当前 graph overview 已整体封装，只适配 planner finding、done、cancelled 三处唤醒摘要，复用既有 JSON 转义封装；删除后捕获的摘要与数据库回读路径都保持数据边界。保留触发编号、操作者目标、提示、删除原因、数据库原文、权限和生命周期。真实隔离 PostgreSQL 的八项普通/特殊摘要回归在修复前失败，修复后的针对性 race 与既有边界测试通过。该处理修正呈现边界，不代表已经证明模型服从攻击、真实利用或鉴权绕过，也不将封装视为权限保证。

2026-11-17 适配三项同源改进，基线 `856515487e5806b438ea1d890322c264db991bd6`：

| 来源与归属 | 本 fork 的适配 |
| --- | --- |
| [RuoJi6/ARTEX PR #123](https://github.com/RuoJi6/ARTEX/pull/123)，head [`f2b7c1ba`](https://github.com/RuoJi6/ARTEX/commit/f2b7c1ba455d158d7d2ce5f82fa674a9d706ccbc)（fork [LXD-8/ARTEX](https://github.com/LXD-8/ARTEX)，AGPL-3.0），base `6997a466`，作者 **LXD-8**，PR 未合并 | 固定前端 `BUILD_ID`：默认 `git rev-parse --short HEAD`，`ARTEX_BUILD_ID` 可覆盖，无 `.git` 回退 `artex`。同一提交两次 `build:static` 的 251 个产物经 find+md5 清单比对逐字节一致，`ARTEX_BUILD_ID` 覆盖生效；非静态 `npm run build` 不受影响。README 方式四/方式五与 CHANGELOG 同步。 |
| [BaaRai/ARTEX PR #257](https://github.com/BaaRai/ARTEX/pull/257)，head [`e7fdc6c9`](https://github.com/BaaRai/ARTEX/commit/e7fdc6c90152633c135ecdfbb2ebd3b97538fcc2)（fork aminasoussi1986-creator/ARTEX，AGPL-3.0），base `c4eb079a`，作者 **aminasoussi1986-creator**，PR 未合并 | 单 profile 任务向进程级熔断器上报成败：`taskLLMStreamHooks` 新增 recordPass/recordFailure，在 complete/stream 的成败判定点调用，经 `llmpool.ShouldFailover/IsHardFailure/TrimErr` 导出包装按 Pool 同一规则 Trip/Pass，`/system/llm/` 健康徽标不再因 Pool 被绕过而失真。我们无上游的 `resetLLMFailStreak`、hooks.current 无 ctx，均按现状适配；新增 7 个测试覆盖调用点契约与接线（成功清 Trip、402 立即 Open、429 降级、ctx 取消与 profileID==0 零写入）。llm-records 空态区分"录制已关闭"。 |
| [BaaRai/ARTEX PR #252](https://github.com/BaaRai/ARTEX/pull/252)，head [`99a0d27f`](https://github.com/BaaRai/ARTEX/commit/99a0d27f885da5166fae344125e2bd8418612db8)（fork renaesop/ARTEX，AGPL-3.0），base `278de8b2`，作者 **renaesop**，PR 未合并 | 附件上传上限 128→512 MiB（按各 file 字段 Size 合并计），请求体另留 1 MiB multipart 开销；超限统一 413 与专门文案，不再与解析错误混在 400。前端 `chatUpload` 发请求前合并预检（mock 同样拦截）；nginx 示例补 `client_max_body_size 513m` 与 `proxy_request_buffering off`。保留本 fork 既有 `defer RemoveAll` 与 nil 守卫；Go 边界测试覆盖两条 413 路径、落盘尺寸与零残留（恰 512 MiB 单文件一例因 race 下耗时裁剪，合并恰限一例已覆盖等值边界），web vm 测试验证预检先于 FormData/fetch。 |

上游 RuoJi6/ARTEX 为根仓库（无 parent/source，AGPL-3.0，module path 仍为 `github.com/Autumn-27/artex`）；本 fork 不含 PR base `6997a466`，与上游已实质分叉，故均为按当前架构的独立适配而非合并。同轮核对的 RuoJi6 PR #159（proxy 故障判定收紧）所修 proxy 池/自动暂停子系统在本 fork 不存在，未采纳；PR #127（前端 Markdown 导出）与 PR #162 的 FOFA 资产同步半部分评估为后续候选（auth 半部分已由本 fork 的 `auth_limiter` 与改密哈希绑定方案覆盖）。本地使用隔离 PostgreSQL 的 `go test -race -count=1 ./server/... ./llmpool/...`、web `node --test` 与 `tsc` 验证通过；PR #67 与合并后的 main 完整 CI 均通过。

2026-11-16 适配 [BaaRai 的 `773fa918`](https://github.com/BaaRai/ARTEX/commit/773fa9183ad455f2f292fe19a8dec600c12c5829) 中恢复会话错误应被处理的改进，作者 **BaaRai**，精确提交许可证为 AGPL-3.0；父提交为 `1cbab7cc3963e9f94a4f5498bff1103913f4a386`，共同初始祖先为 `0ef8561411dd1757e41ba3c45d1436e1fd3774f1`。按当前会话生命周期独立实现：Chat、MainAgent 和 Worker 恢复指定历史失败时，在解锁历史工具和调用模型前返回保留原始原因的错误，现有资源清理继续执行。损坏文件和目录保持原样；缺失历史、无持久化和会话头沿用既有语义。未采用来源中无条件设置会话 ID 的其他变化。真实文件及 SDK 回归、隔离 PostgreSQL 的完整 agent race 验证通过；MainAgent/Worker 的错误传播另有源码审阅，未将 Chat 专项入口测试宣称为三个入口的独立实测。

2026-11-13 适配 [BaaRai/ARTEX 的 `542582e3`](https://github.com/BaaRai/ARTEX/commit/542582e3bcbdf7bbd2486fd8c7d4a7b088df708a) 的飞书序列化请求预算，作者与提交者 **BaaRai**，固定提交许可证 AGPL-3.0，parent 为 `3b6eb2fd2c93c57ab3cd794bf05145443ee88ab2`，共同初始祖先为 `0ef8561411dd1757e41ba3c45d1436e1fd3774f1`。使用发送路径相同的 JSON 编码器测量完整卡片与签名信封，采用保守的 20,000 字节请求预算，保留前缀顺序、实际送达计数与后续批次。完整批次先行检查，避免移除“剩余条目”说明后出现的大小下降造成误拒绝；单条或必要元数据无法容纳时明确失败，不计为送达。离线生产构造器、真实签名算法与完整 notify race 回归覆盖转义、多字节、完整批次边界和输入保留，未向机器人发送测试消息，亦未据此认定旧摘要间歇失败根因。具体投递语义见[通知说明](notifications.md)。

2026-11-10 适配 [lin9527ya/Norma 的 `f46fa0dd`](https://github.com/lin9527ya/Norma/commit/f46fa0dde683bca3a2e9553df633e5b0561912a7) 的 OpenAI 兼容用量解析思路，作者 **lin9527ya**，精确提交为 Apache-2.0；来源相对 vendored `320ae32989da97dd91469bb89164cbfe87d83d5d` 前进 17 个提交，merge base 一致。按字段存在性合并兼容网关的分批累计快照，保留省略或 null 字段，接受显式零及下降修正；缓存读取优先使用标准字段，其次为 [DeepSeek 文档中的 `prompt_cache_hit_tokens`](https://api-docs.deepseek.com/api/create-chat-completion/)，最后为来源的可选 opencode 扩展。别名不相加，标准字段的零值有效，无效可选扩展不影响正文和标准计数。标准 OpenAI 最终完整用量块继续使用原有路径；局部帧处理属于网关兼容能力。保留 Anthropic 有符号差量、OpenAI 最终一次 usage 事件和既有 SDK 补丁，未采用来源的最大值合并或整体依赖升级。生产解析器的声明 JSON 输入及完整 Norma race 回归覆盖这些边界；未据此声明实际提供方流量中的发生频率。补丁归属见 [Norma 记录](../third_party/norma/PATCHES.md)。

2026-11-10 适配 [BaaRai/ARTEX PR #132](https://github.com/BaaRai/ARTEX/pull/132) 的 MCP 版本协商思路（最终 head [`f6583b4b`](https://github.com/BaaRai/ARTEX/commit/f6583b4badfa24cd680301ae74401d97deba3204)，作者 **htjulia / htcom-code**，AGPL-3.0；前一提交为 `934568f33657a2c53583f0b3c921a45253dab2ca`，共同初始祖先为 `0ef8561411dd1757e41ba3c45d1436e1fd3774f1`）。按当前客户端独立实现：HTTP 仍优先声明 `2025-06-18`，支持协商至 `2025-03-26`；旧版 SSE 保持 `2024-11-05`。初始化结果必须包含受支持的版本，随后通知、调用及 HTTP DELETE 使用协商值，自定义头不能覆盖协议状态。初始化省略版本头以支持协商，依据 [MCP 生命周期](https://modelcontextprotocol.io/specification/2025-06-18/basic/lifecycle)与[传输规范](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports)处理后续通信。保留现有授权、同源重定向、捕获、session 和熔断约束；不引入来源的任意版本接收、错误字符串重试或默认协议升级。通过官方 Go SDK v1.8.0 的实际服务端验证两种 HTTP 版本的初始化、工具列表、调用与关闭，声明 JSON 输入验证无效结果拒绝，原有 SSE、凭据与熔断 race 回归继续执行；生产依赖保持不变。

2026-11-07 适配 [BaaRai/ARTEX PR #141](https://github.com/BaaRai/ARTEX/pull/141) 的配置错误传播（head [`a20628d3`](https://github.com/BaaRai/ARTEX/commit/a20628d3348e464317fd670e146e10d7aeb459ee)，作者 **GRAB Racem / BaaRai**，AGPL-3.0）。配置读取或解码失败返回带路径的类型化安全错误，并丢弃部分解析结果；数据库解析、诊断命令与原生启动器据此提供修复提示。该处理遵循 [Unmarshal 的部分解码与错误语义](https://pkg.go.dev/encoding/json#Unmarshal)及 [Go 错误包装约定](https://pkg.go.dev/errors)。错误保留可检查的原始原因，公开诊断只输出类别和位置，避免字段值泄露。环境变量保持优先，缺失文件和显式系统空设备保持可选；有效数据库环境配置下，技能使用非空默认目录并显示警告，保留服务可用性。原生启动器保留已有文件并拒绝设置覆盖。沿用 Go 1.27 的兼容 JSON API、未知字段兼容、现有数据库策略及安装脚本的成熟序列化器。实际 CLI 与隔离 PostgreSQL 验收覆盖错误启动、环境优先级、健康接口和诊断；启动器通过真实 HTTP handler 验证修复页面及文件保留。

2026-10-19 以 `7856b4b5853ad227da41b77188635508479c8a08` 为基线，继续适配四项有明确使用价值的能力：

| 来源与归属 | 当前采用范围 |
| --- | --- |
| [RC-CHN/ARTEX · `d2b11ab`](https://github.com/RC-CHN/ARTEX/commit/d2b11ab3674f426a6f9044ce96be40c6736a1a0a)，作者 **RuochenPan / RC-CHN**，AGPL-3.0 | 固定 Norma v0.4.3 上独立适配流式命令输出、分页读取、搜索分配和取消处理。原始 upstream 哈希与补丁许可保留；未引入来源的文件 CAS、远程 Runner 或整套应用。具体兼容边界见 [Norma 补丁记录](../third_party/norma/PATCHES.md)。 |
| [BaaRai/ARTEX PR #102](https://github.com/BaaRai/ARTEX/pull/102)，head `283348ef8573da36db79e699b9ac0e5324953a91`，作者 **BaaRai**，AGPL-3.0 | 按当前账本、任务归属和归档模型实现任务结果卡及 UI。继续完善真实复测历史的归档恢复、运行竞态与会话归属；没有把来源的 benchmark 声明当作已验证收益。计量范围见[任务结果说明](task-outcomes.md)。 |
| [jkl2825/artex-evidence-gate · `6603fb51`](https://github.com/jkl2825/artex-evidence-gate/commit/6603fb51d5e2c4894d9a858c8fb1cf8348c1731a)，作者 **jkl2825**，AGPL-3.0 | 独立实现 observation→资格记录→fact 的可追溯链，接入现有执行记录与 CAS 流量快照、检索、展开、冷压缩和归档。资格限定来源记录完整性，业务语义保持未知；不移植来源的通用 HTTP 执行器、baseline 复用或 thread/planner 架构。来源为独立导入根，未证明共同 Git 祖先。见[证据说明](evidence-provenance.md)。 |
| [RuoJi6/ARTEX PR #17](https://github.com/RuoJi6/ARTEX/pull/17)，head `c594efd2b14bfda4e2c067896879e57e618a8830`，作者 **adeljck**，AGPL-3.0 | 借鉴离线包思路，按本 fork 已验证发布镜像、OCI 身份、私有输入排除和现有构建入口独立实现。来源 PR 关闭且未合并；本 fork 的实际双架构验收分别记录，不继承来源自述。见[离线部署说明](offline-deployment.md)。 |

性能对比使用真实固定文件与命令，结果仅适用于记录的场景。任务、来源、语义和归档的新边界使用隔离 PostgreSQL 验证；离线安装使用无外网、空镜像仓库的真实 Docker 环境。新功能无需先被描述为已有缺陷，采用依据是明确收益、架构契合及可验证的维护成本。

采用时保留来源作者与许可；改写部分及本 fork 的兼容、安全和恢复完善另行说明。原有来源监测的事件游标没有因本次功能集成而推进，元数据枚举仍不代表全部源码审计。

2026-10-19 借鉴 [ylh440104/ARTEX · `04569b54`](https://github.com/ylh440104/ARTEX/commit/04569b54bc5fcd419bdefb3da2e2136f2f7ff8c5) 的错误响应防护线索，作者 **ylh440104**，精确提交许可证为 AGPL-3.0。来源是导入快照，未能核实共同 Git 祖先；保留具体提交和许可证证据，没有整体复制历史。

改动前，认证后的文件、数据库和网络错误可经统一写入器直接返回内部诊断。按 [OWASP 错误处理指引](https://cheatsheetseries.owasp.org/cheatsheets/Error_Handling_Cheat_Sheet.html) 独立实现：意外的 5xx 返回固定通用文本，保留状态码、JSON `error` 字段和普通 4xx 提示；明确编写的配置恢复、服务可用性及部分完成说明使用单独的公开消息入口，不传入原始错误。另在模型代理校验源头移除完整 URL 回显，保留既有代理类型及路由行为。没有采用来源的正则脱敏和 panic 包装器；这不是所有响应、日志或流式消息的通用凭据清理。纯合成回归及固定 HEAD 的 CI 用于验证本轮边界，不代表已发生匿名凭据泄露。

2026-10-17 适配 mhtsec/ARTEX 的凭据正文边界：固定提交 [`2d1e156`](https://github.com/mhtsec/ARTEX/commit/2d1e156da4d17e1c48dad457ae62697eb1aef285) 的读取时限与收尾，结合前序 [`2402535`](https://github.com/mhtsec/ARTEX/commit/2402535a9bcef55eb6d7f11fa74d182647ea751c) 的 4 KiB 上限和单 JSON 完整性思路，作者 **mhtsec**，AGPL-3.0。共同初始祖先为 `0ef8561411dd1757e41ba3c45d1436e1fd3774f1`，精确提交的许可证和来源证据保留在任务本地监测记录。

本地合成请求复现了原入口接受超大正文和第二段 JSON、慢速正文持续占用读取的问题。按当前认证架构独立封装三个凭据接口的正文保护：入口立即建立大小与读取时限，完整解码和 EOF 后才恢复连接复用；限流、数据库、身份、跨源与 Basic Auth 的提前拒绝也处理未读正文。保留未知小字段兼容、初始化原子写入、密码 CAS、已有会话撤销和 cookie 契约。实现依据 [Go MaxBytesReader](https://pkg.go.dev/net/http#MaxBytesReader) 与 [ResponseController.SetReadDeadline](https://pkg.go.dev/net/http#ResponseController.SetReadDeadline) 的实际传输语义，验证区分内存 recorder 与真实 HTTP/1、HTTP/2 服务。测试入口只在显式设置隔离 `ARTEX_PG_DSN` 时探测数据库并获取套件锁，纯内存回归避免启动时无条件探测应用配置中的数据库；完整数据库套件仍需显式提供隔离 fixture。

本轮只采用这项有当前代码重叠且可复现的改进；来源的数据库会话重构、远程 Runner/资源库、DrostBench 适配及无当前调度分支重叠的日历修复分别保留为候选。源码元数据枚举、提交抽样与具体差异审阅的范围在本地记录中分别说明。

2026-10-16 的后续完善以 `fe1a38c9a7abe14a3056867fdd86006e65bfa66d` 为基线，优先采用本地可复现的正确性与网络路由改进：

| 来源与归属 | 本 fork 的适配 |
| --- | --- |
| [sehoon123/ARTEX · `bec89a8`](https://github.com/sehoon123/ARTEX/commit/bec89a8f04b9adf6200f99b4df497617e01e3aa2)、[`9ea3cf6`](https://github.com/sehoon123/ARTEX/commit/9ea3cf6c158d260b86721bf58ecc01d3c4b05e69)，作者 **SH Jung / sehoon123**，AGPL-3.0；审阅 source head `3ce884060268d5670e2d3a0429beb24b91380fd2` | 原转发代码仅设置环境变量，合成代理实测未收到请求而目标被直连。使用兼容 Node 22.12 的锁定 Undici 与独立 dispatcher，并要求 Chromium 对回环目标走显式代理；保留默认 TLS 验证和明确的 `insecureTLS` 开关，没有采用源实现的无条件证书跳过。 |
| [RuoJi6/ARTEX PR #14](https://github.com/RuoJi6/ARTEX/pull/14)，head `6a3d39e969ee6f450194cb7408c4db8f191da3f8`，作者 **ji ruo / RuoJi6**，AGPL-3.0 | 只借鉴无效代理应报错的窄切片。非法代理 URL 在本地更新 fixture 中曾意外直连，现于建立客户端时校验并向两个更新入口传播脱敏错误；不增加独立更新代理设置。 |
| [RC-CHN/ARTEX · `05a86185`](https://github.com/RC-CHN/ARTEX/commit/05a861856c69ddbbf4b904680ea984ca2757519f)，AGPL-3.0，作者 **RuochenPan / RC-CHN**，补丁范围见 [Norma 补丁记录](../third_party/norma/PATCHES.md) | 合成工具证实流中断后未闭合参数会被修复成 `{}` 并真正执行。丢弃未提交输入，保留已提交调用的结果与对话配对，中断后不继续启动排队工作，不自动重放工具；按当前执行器生命周期适配。实际成功、实际错误、结果未知及未执行使用不同回执，审批与工具钩子共享该轮取消范围。 |
| [mhtsec/ARTEX #9](https://github.com/mhtsec/ARTEX/issues/9)、[#10](https://github.com/mhtsec/ARTEX/issues/10)、[#11](https://github.com/mhtsec/ARTEX/issues/11)、[#12](https://github.com/mhtsec/ARTEX/issues/12) 的公开问题线索（报告者 **rahul05ranjan**） | 在当前代码逐项复现后独立修复目标 IPv4/端口边界、未知等级排序、UTF-8 文件名截断和证据围栏。问题中旧 server 文件名帮助函数在当前基线不存在，因此只修复仍存在的报告及目标提取路径；未复制未核实的历史实现。 |

上述代码来源的共同初始祖先和 exact-head AGPL 许可证据保留在任务本地监测记录；这些是有界提交与问题审阅，不代表全部 fork 的完整代码审计。代理传输遵循 [Undici ProxyAgent](https://github.com/nodejs/undici/blob/v7.30.1/docs/docs/api/ProxyAgent.md) 与 [Go Transport](https://pkg.go.dev/net/http#Transport) 的契约；证据围栏依据 [CommonMark fenced code blocks](https://spec.commonmark.org/0.31.2/#fenced-code-blocks)。

采集模板需将 `runtime_harvest.js`、`runtime_transport.js`、`package.json` 与锁文件一起复制并执行 `npm ci`。浏览器仅支持无需认证的 HTTP/HTTPS/SOCKS5 代理；携带 userinfo 的代理在启动前明确拒绝，避免把代理凭据发送给目标站点认证挑战。全局环境配置仍按脚本既有优先级选择单个代理，不增加按主机例外或代理失败直连策略。合成 HTTP、HTTPS/CONNECT 和现有 Chromium 回环测试验证本次路由；不代表真实目标授权或生产网络验收。

流中断修复针对明确流错误或取消；没有重新定义正常 EOF 或输出长度截断语义。忽略 context 的工具仍可能继续外部操作，终止回执不能证明副作用撤回。目标提取遇到第一个无效数字地址时拒绝，避免从该地址的端口后缀重新提取另一个域名。

审批模型全错误重试、自主排队取消、独立更新代理设置、额外语言和远程 Runner 继续保留为独立候选，未因出现新提交而自动扩大产品范围。

2026-10-16 适配 [RuoJi6/ARTEX PR #13](https://github.com/RuoJi6/ARTEX/pull/13) 的 HTTP 尝试限流（固定提交 [`bfc5e623`](https://github.com/RuoJi6/ARTEX/commit/bfc5e6236e7197868f2ed8d0598101eb3de7dc0b)，作者 **ji ruo / RuoJi6**，AGPL-3.0）。共同初始祖先为 `0ef8561411dd1757e41ba3c45d1436e1fd3774f1`；围绕当前架构改写，不整包合入源提交。原有 SDK 在逻辑调用前计数，连接和空响应重试不占新额度，分钟令牌桶还会在同一滚动窗口补充额度。现在每次 HTTP 传输准入都检查两个窗口，缓存重建保留同配置的历史；保留现有调用超时、会话头、捕获、额度识别、故障转移与缓存版本保护，不增加 Norma 依赖补丁。

模型页的每秒与每分钟限速同时生效，`0` 关闭对应窗口。例如 `10/s`、`45/min` 表示任意滚动一秒最多 10 次、滚动一分钟最多 45 次 HTTP 尝试，失败尝试和 SDK 重试也计数；不会把未使用额度累积到下一窗口。大于等于 1 的小数向下取整，小于 1 的正数表示延长单次间隔，例如 `0.5/min` 为两分钟一次。配置变更保留已经准入的历史并唤醒等待者；取消等待不预占未来额度，等待时间包含在已有整次调用超时内。无效、非有限或超出可表示范围的值在保存前拒绝。

范围是**同一进程内的同一持久模型配置**，全局环境配置使用独立历史；多个配置即使共用一个上游账号也各自计数，多实例和重启不共享历史。持久配置快照过期、读取或构建失败时，热更新返回错误并保留已有运行状态，不将其重新解释为独立环境配置；没有可用持久配置时保留环境变量启动路径。这不构成所有配置写入和全局安装的完整事务。它限制 HTTP 传输准入，不保证远端到达时间、请求完成并发数或 FIFO 顺序，调整限速不撤回已经准入的请求。为限制高流量下的内存，按小于 10ms 的区间保守合并记录，最多额外等待不足 10ms，每配置约保留 6,002 个时间桶；单进程遇到的配置历史保留到退出。传输遵循 [Go RoundTripper 的并发与请求体关闭约定](https://pkg.go.dev/net/http#RoundTripper)，等待遵循 [context 取消语义](https://pkg.go.dev/context)。本地合成 HTTP 和虚拟时间回归覆盖 45/min、10/s、双窗口、三种协议的流式/非流式及重试、配置重建、取消和过期缓存构建；不以此声称真实上游账号的额度验收。

本轮还核对了 RuoJi6 PR #12 的模型审批重试：已有 SDK 覆盖建连及部分空响应恢复，审批流中断仍有独立恢复空间，但源实现重试全部错误和无效裁决，增加预算、配置和审计成本。缺少实际收益证据时暂缓，不引入新的审批策略。RC-CHN 的排队意图取消属于新增自主规划能力；现有人工任务控制已可移除排队工作，因此暂缓。sehoon123 的 api-recon 代理转发在该轮暂缓，现已按上面的后续复现与适配处理；独立更新代理、额外语言及离线工具包也分别保留证据与范围，不将部分提交取样称为全部代码审计。

2026-10-15 借鉴 [RuoJi6/ARTEX PR #11](https://github.com/RuoJi6/ARTEX/pull/11) 的五类设置删除确认（固定 head `c6ea8ee6a4d8e430aeb540c0c99c43d98c9fa7dc`，实际作者 **adeljck**，AGPL-3.0），按当前组件和中英文独立改写。对应源提交为 MCP [`e336dba`](https://github.com/adeljck/ARTEX/commit/e336dbaeda505e0a11d1dc4384e400dff18c4ce5)、自定义工具 [`34e1083`](https://github.com/adeljck/ARTEX/commit/34e1083158f0001e59f11d3f1e7086827b836d66)、通知 [`aec6e7b`](https://github.com/adeljck/ARTEX/commit/aec6e7bb0d93c36d59980a1f4fb36a860a1b6ca4)、拦截 [`9d8f49a`](https://github.com/adeljck/ARTEX/commit/9d8f49a120a210b6c822e9c3fed55c9ef874691b)、模型 [`5d954f8`](https://github.com/adeljck/ARTEX/commit/5d954f88fc297c2aa9b28a241fd00d92d9b144a1)。PR base 到 head 的祖先关系已核对；未证明候选与当前 main 的共同祖先，因此不宣称直接 cherry-pick。

删除前说明目标和影响：MCP 同时删除 Agent 可见性；通知同时删除投递记录；模型删除可能调整已有任务的配置链和回退；拦截删除影响后续规则匹配。工具配置删除不承诺立即停止已经运行的调用。只有确认才提交，取消与初始焦点采用安全选项，提交中防重入，失败保留可重试对话框；保留默认模型、内置工具及后端保护。复用 [Radix AlertDialog 的受控异步关闭](https://www.radix-ui.com/primitives/docs/components/alert-dialog#close-after-asynchronous-form-submission)和 [WAI-ARIA Alert Dialog 语义](https://www.w3.org/WAI/ARIA/apg/patterns/alertdialog/)，未为开关和保存增加确认，也未新增依赖。

实际页面验收另外发现通知 mock 缺少 `/notify/meta`，空对象使页面访问 `kinds.find` 时崩溃。围绕当前演示接口补齐完整元数据、明确合成且停用的渠道和合法空投递页；删除只修改内存副本并同步列表/计数，未支持的 `/notify` 写入明确报错。未改动真实后端或发送通知，也不将演示回归当作真实渠道投递验收。

同一验收还复现长渠道名将删除控件推出卡片：1440px 下按钮边界超出卡片，中心命中外层网格，真实鼠标无法点击。仅调整通知卡片的最小内容宽度、名称截断及控件禁止收缩，完整名称保留在提示与确认内容中；没有隐藏控件或改动侧栏偏好。

同一 PR 的 RAG 和 Makefile 没有整体引入：RAG 的凭据响应、设置校验、来源撤销、网络与输出预算、任务归档契约仍需完整适配；重复构建入口没有替代当前脚本。jiwoochris PR #34 的 MCP 卡片和 PR #30 的报告重试已覆盖，未重复采用；自动侧栏折叠会改变已保存偏好，任务表隐藏列尚无当前缺陷复现，不据此移植。

2026-10-14 另适配 [jiwoochris/artex-global PR #34](https://github.com/jiwoochris/artex-global/pull/34) 的 MCP 卡片部分（最终 head `9fdfd69d0e92ee590e6437ca7b5f04c3568bb93d`，作者 meowassassin，AGPL-3.0）。当前展开侧栏、1100px 视口中的卡片宽度为 183px，启用及删除控件会超出卡片并被裁剪；调整卡片列数断点和传输标签收缩规则后，实际组件的控件边界、鼠标命中及键盘焦点均通过验证。覆盖 320px 中文、1100px 中英文及 1440px 英文；mock 不持久化启用状态，未将其视为服务状态验收。保留现有侧栏偏好、任务表格列和全部配置行为。仓库旧名称 `jiwoochris/artex-ko` 仍作为增量监测键，通过别名记录对应新名称。

2026-10-14 借鉴 [BaaRai PR #92](https://github.com/BaaRai/ARTEX/pull/92)（head `c191b3b6e70ed4c4194d19d0ce2dfa276b8f9443`，作者 BaaRai，AGPL-3.0），补齐任务详情的聚合指标。真实 PostgreSQL 和已认证 API 回归复现列表非零、详情全零的问题；列表和详情现在共用 DTO 填充，详情查询仅聚合当前任务，复用现有 SQL 计数。保留结果活动的 token 口径、目标及运行中意图、内存 heartbeat、归并案例与原始上报的区别、空任务省略字段、归档依赖和现有可降级读取行为。没有引入来源每次查询全部任务的实现。

同轮适配 [RuoJi6 PR #9](https://github.com/RuoJi6/ARTEX/pull/9)（head `b9b137dc914139194a6f0debfb2d1552c79bf525`，作者 ji ruo / RuoJi6，AGPL-3.0）的 HTTP 选中复制修复思路。通过 DOM Range 端点映射原始文本位置，保留 CRLF、LF、单独 CR、连续空行、跨高亮片段及反向选择；仅处理完整位于当前报文内的单段选择。实现遵循 [copy 事件](https://developer.mozilla.org/en-US/docs/Web/API/Element/copy_event)的 `clipboardData.setData` 和取消默认行为语义；跨组件选择、无有效选择或剪贴板事件不可用时保留原行为。隔离 Chrome 挂载实际组件验证修复前后的 DOM 与复制事件，追加 Unicode 和节点边界回归；合成事件验证不等同于操作系统剪贴板验收。

2026-10-13 借鉴 [RuoJi6 的审批检索 `2f2b78c`](https://github.com/RuoJi6/ARTEX/commit/2f2b78cc78ac9ca81c47f67ad45841828571a8a5) 与 [人工裁决来源 `97213e3`](https://github.com/RuoJi6/ARTEX/commit/97213e357b6b49edb3a5c760c235658e2ca30981)（作者 ji ruo / RuoJi6，AGPL-3.0），按当前分页和审批事务适配。全局及任务内审批记录支持内容搜索、UTC 创建日期范围和人工来源筛选；人工决定仍只允许从待审批状态原子提交，超时、取消和执行结果关联沿用现有保障。来源提交中的脚本快照、脚本策略配置和旁路问答布局没有整体移植。

同轮适配 [jiwoochris/artex-ko PR #30](https://github.com/jiwoochris/artex-ko/pull/30)（head `06ae2504d454320b227fd4f623ecf29d269bd223`，作者 jum-apzn，AGPL-3.0）的报告加载状态：读取错误显示可重试提示，成功读取空内容才显示暂无报告；切换任务隔离请求和可复制内容，沿用当前翻译系统。另借鉴 [BaaRai 的 `94efd1c`](https://github.com/BaaRai/ARTEX/commit/94efd1ca316fadd8b0f487a48a638a8a435075ef)（作者 BaaRai，AGPL-3.0），修复新建技能遗漏的 YAML 安全序列化：通过已有 yaml.v3 编码字符串和 MCP 列表，实际技能加载器验证冒号、多行、分隔符和中文往返，保留 Markdown 正文、空值省略及冲突处理；没有复制自定义标量编码器或启动检查机制。

还适配 [BaaRai PR #67](https://github.com/BaaRai/ARTEX/pull/67)（head `8f4dfe0aae12c245df5d7d5fcb2476185edc41f3`，作者 BaaRai，AGPL-3.0）的存储 API Key 归一化：模型配置测试使用存储 Key 时，去除与运行时相同的外围空白。通过本地模拟提供方复现外围换行导致非法请求头，并验证修复、表单值优先级及配置原值保留；没有改动 session header 的现有语义。来源 PR #75 所述只传 profile_id 的测试入口不适用于当前界面调用，端点回填作为独立 API 完整性候选保留。

本 fork 进一步收紧技能创建的文件边界：完整编码在写盘前完成，持有 `os.Root` 并排他创建目录及文件。实际并发请求复现了旧实现两个请求同时成功的问题；现在只有一个返回 201，其他同名请求返回 409，保留成功请求的内容。已有目录、符号链接和无关文件保持，失败清理仅涉及本次创建的文件及空目录，不使用递归删除。

2026-10-12 还吸纳 [jiwoochris/artex-ko PR #25](https://github.com/jiwoochris/artex-ko/pull/25) 的路径规范改进（head `d0c76b2875e68a075b832ded4d019afc6d9d5166`，作者 jaelim8789-glitch，AGPL-3.0）：技能文件 API 的输入、列表及响应始终使用 `/`，仅在文件系统边界使用本机路径。保留全部字符、编码和越界检查；六种原生 runner 直接执行嵌套中文文件的列表、读取、写入、建目录及删除往返回归。未引入来源 PR 中无关的 Python 解释器探测变更。

2026-10-12 的同步结果修复以 `146e560d308aa26b8371c60441d7b2f4ea04c879` 为基线，借鉴 [sharenjun 的 `19d9bbc`](https://github.com/sharenjun/ARTEX-main/commit/19d9bbcebfb56a6a8dff467c5357ee0a23d1e7b2)（作者 sharenjun，AGPL-3.0）对部分同步和截断的明确报告，按当前同步 API 重新实现。保留每目标、每类型 5000 条保护上限，区分达到上限与确认还有记录；报告无效记录、派生 IP 和企业范围写入错误，避免前端把未完成结果显示为成功。计数表示成功资产写入次数，包含更新和重复源记录，不代表新建或唯一资产数。请求取消后停止后续操作，已完成写入保留；遵循 [Go context](https://pkg.go.dev/context) 的请求取消传播和 [MCP 工具规范](https://modelcontextprotocol.io/specification/2025-11-25/server/tools#error-handling)的错误报告语义。

本次采用上述结果正确性部分。上游持久化同步历史、后台恢复和独立任务完成协议涉及新的状态模型，仍作为单独候选保留；没有整体合入其业务映射、任务状态机或 CI。jiwoochris PR #22 的认证、初始化、密码长度和连接池补强已存在于本 fork 的 `a951e4a` 及后续改进中，本轮确认无须重复引入。

2026-10-11 的安全与可靠性增量以 `9b531c1850e789d4175bb7490be4e9208e50b0a3` 为基线：

| 来源 | 采用方式 |
| --- | --- |
| [jiwoochris PR #20 · 6f8e1b2](https://github.com/jiwoochris/artex-ko/pull/20)，合并作者 Jiwoo Chris Jung / jiwoochris | 借鉴首次设密所有权和改密撤销会话；使用独立 HMAC 域与当前数据库密码哈希，每次请求验证，保留现有 503、数据库原子初始化、限流、CSRF 和共享管理员。没有复制来源早期忽略数据库错误及仅用进程锁的实现。 |
| [sharenjun · be2de18](https://github.com/sharenjun/ARTEX-main/commit/be2de18d5a5f759bbce7f3c4b08d484cf7d142c4)，作者 sharenjun | 重写工作区和聊天附件文件访问为持有的 `os.Root`，保留原 API；本轮完全没有文本/工具产出的正常完成改为模型错误，保留工具后静默完成和取消/预算语义。 |
| [sharenjun · 032f81b](https://github.com/sharenjun/ARTEX-main/commit/032f81b861e308491b772674e49e2b3a51143536)，作者 sharenjun | 使用现有 yaml.v3 的节点树更新技能元数据，保留未知值及正文；MCP 更新清除旧 `mcp` 别名，无法安全处理的合并继承或别名关系返回错误并保留文件。 |

上述来源均为 AGPL-3.0，保留原作者归属；本 fork 根据当前架构适配，没有整体覆盖来源文件。当前管理员会话升级需重新登录；首次设密操作见 README，运行与文件访问边界见 SECURITY.md。

2026-10-10 的功能集成以本 fork 的 `62b30f715c46676f5081162222d1dc62ed3dfa91` 为基线。采用下列具体提交的功能或思路，按当前 Go / Next.js、共享管理员认证和任务生命周期重新实现；不是整体合入各 fork，也不是对缺失原始 PR 的身份认证。

| 来源 | 有价值的差异 | 本 fork 的实现 |
| --- | --- | --- |
| [jiwoochris/artex-ko · 310fbb5](https://github.com/jiwoochris/artex-ko/commit/310fbb5789331ea8208c864dcd880dfed2d8dfdf) | SSE 断线时补取会话 | 当前会话串行补取所有缺失页，按序号去重；切换任务、会话或恢复连接后丢弃旧响应。继承会话保持只读。 |
| [RuoJi6/ARTEX · 3254c90](https://github.com/RuoJi6/ARTEX/commit/3254c90a03a06e0b121ce2ac92ccf2d7752d94db)、[98321d8](https://github.com/RuoJi6/ARTEX/commit/98321d826265b317a6da7d71ecb0fb6f7ed1271a)、[0af7132](https://github.com/RuoJi6/ARTEX/commit/0af7132ab74103ea087aacbcf028965041a63f1f) | 日历窗口、连续日期范围、暂停来源 | 对已有任务启用每周或一次计划；明确时区，窗口并集，持久化暂停来源，复用当前准入、FIFO、归档和删除屏障。 |
| [dtqdtq01/artex-custom · f801877](https://github.com/dtqdtq01/artex-custom/commit/f8018775096c6746e7d2069e397826111c9f42c1)、[943eaa2](https://github.com/dtqdtq01/artex-custom/commit/943eaa24534e18aee4759d9a2c3188fd1a6e8a86) | 人工备注、处置归属和即时刷新 | 服务端共享管理员归属；分页备注、事务写入、继承与归档限制；人工处置保存当时状态，自动变化保留历史信息。备注完整归档恢复。 |
| [Rycar1/ARTEX · f07acef](https://github.com/Rycar1/ARTEX/commit/f07acefdab5fa312cc16bf87f082d6e7b4751a9e) | 失败冷却并扩展扫描，减少队首阻塞 | 当前项目没有该旧 Reviewer 扫描器。现有任务出队后执行，失败终结并继续下一项；增加实际失败和取消回归测试，保留现有队列实现。 |

来源作者分别为 jiwoochris、ji ruo / RuoJi6、dtqdtq01 和 Rycar1；具体作者信息以链接提交为准。沿用仓库 AGPL-3.0 许可与现有来源记录。

## 时间窗口

每周计划使用 ISO 星期（周一为 1，周日为 7）；结束时间早于开始时间表示跨午夜。一次日期范围从首日开始时间连续运行到末日结束时间，采用 `[开始, 结束)`。日期与时间都在计划保存的 IANA 时区解释，默认 `Asia/Shanghai`，不会随服务器时区变化。

夏令时重复的本地时刻选择最早对应的实际时刻；不存在的本地时刻会使一次计划校验失败，重复计划跳过该次窗口。Go 对本地时间歧义的行为见 [time.Date](https://pkg.go.dev/time#Date)，实现使用显式边界计算及测试确定本项目规则。

多个启用计划绑定同一任务时，只要任一窗口开放即可运行。手动暂停优先；立即运行是显式恢复，会启用计划并保留覆盖到下一个窗口结束。一次计划已经过期时需修改日期。计划的“窗口开放”与任务的“运行中 / 排队中”分别展示，受现有模型配置和并发上限约束。

重启只按当前窗口协调任务，不补跑过去的窗口。关闭窗口先落库暂停与撤销排队，再停止执行。停用、删除或移除最后一个计划后，已有计划暂停转为手动暂停，避免意外启动；正在运行的任务保持当前状态。恢复的归档暂停也归为手动，日历绑定保留。

## 审批历史检索

历史列表与任务内列表的 `q`、`created_from`、`created_to` 可与已有状态、来源和分页参数组合。`q` 去除两端空白后最多 200 个 Unicode 字符，按字面内容忽略大小写匹配命令输入、原因、审计信息及仍可用的会话标题、任务字段和规则名称。`%`、`_`、反斜杠按字面字符搜索，采用 [PostgreSQL LIKE 转义规则](https://www.postgresql.org/docs/current/functions-matching.html#FUNCTIONS-LIKE)。`#123` 这样的正整数编号只匹配对应审批 ID。

日期采用 `YYYY-MM-DD`，明确按 UTC 解释，首末日均包含；数据库使用首日零点到末日次日零点的半开区间。开始日期晚于结束日期时返回校验错误。列表计数与内容使用相同过滤，删除任务后仍可检索审批中保留的字段；不会为已缺失的标题或任务文本补造历史快照。

`decision_source=manual` 表示最终人工允许或拒绝，不代表独立用户身份。新的人工决定在同一原子更新中记录来源；旧记录仅在审计中存在准确的“人工允许执行 / 人工拒绝执行”且状态相符时推断。初始规则、模型原因与审计内容继续保留，取消或超时不归为人工操作，缺少旧审计的记录保持原有信息。

## 备注与人工处置

现有认证仅提供一个共享 ARTEX 管理员，备注不承诺逐人审计。正文为 1–8000 个 Unicode 字符；只允许来源上下文修改，继承上下文可查看，归档排队及归档过程中冻结写入。归档恢复保留备注、作者、时间、ID 与最后人工处置信息；内部备注不自动写入公开漏洞报告。

最后人工处置记录保存 actor、时间和当时的状态，状态与记录同事务提交。自动复测或 Agent 改变状态后保留这条历史记录；界面展示其历史状态，不将其视为对新状态的人工认可。重复提交相同状态不刷新记录。

## 实现参考与边界

[MDN SSE 文档](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events/Using_server-sent_events)说明了断线重连、事件 ID 与代理缓冲。补取仅在实时连接断开时工作；代理仍应禁用缓冲。页面切换会丢弃进行中的旧补取响应，已有 HTTP 请求可能完成。

备注、归档和任务控制沿用数据库事务与既有锁序；[PostgreSQL 显式锁文档](https://www.postgresql.org/docs/current/explicit-locking.html)为并发控制参考。本轮没有移植其他 fork 的多账户认证、AI 自动忽略发现、强制出站标记或可覆盖正式发布资产的流程。

## 扩展来源筛选：2026-10-14

本轮将发现范围扩大到监测名单以外的同名、改名仓库和较早 fork。GitHub 元数据枚举返回 841 个同名仓库、765 个原始网络 fork；具体审查采用分层提交样本，不代表对全部仓库完成代码审计。

- 借鉴 [6ccg/ARTEX 的 `cb5dfec`](https://github.com/6ccg/ARTEX/commit/cb5dfec8fcc3844bd7d56f3e208ff1cb1a34d4b0)（作者 6ccg），修补当前 `go-mitmproxy v1.9.2` 在 SOCKS5 拨号失败后关闭 nil 连接的问题。官方 `v1.9.3` 仍包含该代码，因此只固定原版本的运行包并应用小补丁，保留原 MIT 许可证、文件来源和校验清单；没有引入来源仓库的整体 vendor、代理架构或 Docker 出站策略。维护及回归方法见 [依赖补丁说明](../third_party/go-mitmproxy/ARTEX-PATCHES.md)，本地模块替换沿用 [Go 官方 replace 机制](https://go.dev/ref/mod#go-mod-file-replace)。
- 借鉴 [wufufu770/reArtex 的 `b85d2d9`](https://github.com/wufufu770/reArtex/commit/b85d2d974111b226b1a1f0291437f19a4ac745fd)（作者 wufufu770），为 `deny/ask` 正则规则增加 JSON 解码后独立字符串值匹配。`allow` 继续仅匹配原始参数，避免无关字段扩大自动放行范围。原始参数仍用于审计和模型复核；保留启用范围、优先级与 first-match，不跨字段拼接，不采用来源的凭据短路表或工具 ask 策略。它补齐等价转义的确定性匹配，不构成完整命令语义沙箱。
- 借鉴 [RC-CHN/ARTEX 的 `9278fb7`](https://github.com/RC-CHN/ARTEX/commit/9278fb7c4066234bdd19729cfec8a94cf14978a1)（作者 RuochenPan / RC-CHN），将工作并发设置同步到已有任务的常规 Worker 池。扩容增加可用循环；缩容立即限制新工作准入，已经执行的工作自然完成。池独立取消并等待动态循环退出，保留任务暂停、终态、删除、归档、deadline、预算与既有 inflight 保障。设置成功保存后读取最新持久值，读取失败保持全部现有池容量；配置查询等待不会占用停止任务需要的锁。若保存后同步失败，返回明确的部分完成错误，用户可重试。任务并发上限与常规 Worker 上限各自独立，已有临时 intervention 路径保持原行为。

三项 ARTEX 来源沿用 AGPL-3.0，底层 MIT 依赖保留其原许可与作者。采用方式为围绕当前架构重写或应用单独依赖补丁，不将 fork 提交认证为缺失的原始 PR。

当时暂缓的 Norma 连续 tool 消息和 MCP 熔断现已按下述边界适配。lin9527ya 的公司知识共享仍需明确授权与来源生命周期。seongilp 的全量 scope overview 与当前按需 `list_companies` 契约冲突；旧 Windows PowerShell 启动器需适配现有初始化令牌和进程监督，不直接移植。M0dred 清除的 postcss 附加混淆内容不存在于当前文件。

## 后续采纳：消息协议、故障隔离与可选工具

- 适配 RuochenPan / RC-CHN 的 [`956abad7`](https://github.com/RC-CHN/ARTEX/commit/956abad73e9f88cd9f4dcc37036af4344bf2f3ba) 与 [`568ad83a`](https://github.com/RC-CHN/ARTEX/commit/568ad83a2e5978ec2546434c832bc6076ae86bce)：压缩摘要置于存活工具交换之外，Session 模型引用使用实际排序；OpenAI 编码器按紧随 assistant 的连续工具结果校验，保留合法反序并行结果、原始历史和合法空结果。官方 Norma v0.4.3 的依赖闭包固定到 [third_party/norma](../third_party/norma/PATCHES.md)，三个消息协议生产文件应用窄补丁，另修补两处容量运算（共四个生产修改路径）；没有整体引入 RC 模块或升级到 v0.4.4。原版本树没有许可证文件，附带官方后续明确的 Apache-2.0 文档并准确记录来源；RC 补丁保留 AGPL-3.0 来源边界。保留测试范围与原版本既有失败分别记录，根 CI 显式执行嵌套模块回归。NOA 仍为默认关闭的实验设置，局部请求复现不等于所有真实任务失败。
- 借鉴 lin9527ya [`24b776e0`](https://github.com/lin9527ya/ARTEX/commit/24b776e09716013b50e4aa2c72e2cc581ba0017c) 的并发与熔断思路，原创实现每个 remote MCP Client 的状态机，没有直接 cherry-pick，也没有声明已证明共同 ancestry。HTTP 与 legacy SSE 共用可取消请求准入；默认最多两个同时请求、五次连续传输故障后冷却一分钟，冷却后仅一个恢复探针。调用者取消、关闭连接及合法 RPC 业务错误不计服务故障；旧 epoch 结果不能清除新的熔断。保留同源、AskUser/Capture 和原有初始化/通知语义；不重放有副作用请求。恢复策略参考 [Microsoft Circuit Breaker pattern](https://learn.microsoft.com/en-us/azure/architecture/patterns/circuit-breaker)，取消遵循 [MCP 生命周期](https://modelcontextprotocol.io/specification/2025-06-18/basic/utilities/cancellation)的既有边界，不宣称远程服务器一定停止已开始的操作。
- 围绕当前 Python 自定义工具修复取消与超时的进程树收敛：Unix 使用所属进程组，Windows 在句柄绑定的 Job Object 分配成功后才放行用户脚本，输出管道等待设限。保留正常完成时已有后台行为、JSON 参数、工作目录和环境；这是可实测的生命周期修复，不是 shell ulimit、CPU/RAM 配额或完整沙箱。参考 [Go os/exec](https://pkg.go.dev/os/exec) 和 [Windows Job Objects](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects)；六种原生 runner 执行合成 Python 回归。
- 借鉴 RC-CHN [`c65a1cdd`](https://github.com/RC-CHN/ARTEX/commit/c65a1cdd10ad3109cd60d3ca4ee9cf608c2584da)，新增 Nuclei/Vulnx 可选工作流与只读诊断，准确区分情报候选、模板覆盖和验证发现。没有复制预装镜像声明、启动播种、自动下载或强制默认启用；沿用当前技能分发与用户修改/删除保留规则。使用说明见 [可选安全工具](security-tools.md)。

远程 Runner/预热涉及当前依赖尚无的 ExecutionRuntime、租约与文件一致性，需要独立部署和真实容器验收；本轮不加入不可用骨架。公司全量知识共享没有替代现有显式、直接、实时过滤删除来源的只读继承。完整资源配额、默认公司共享及分布式执行没有实现，也不以这次回归作为它们已完成的证据。

## 服务器环境、便携更新与账本查询：2026-10-20

- 依据 LRTK-CODER 的 [`a83040df`](https://github.com/LRTK-CODER/ARTEX/commit/a83040df135f70d61f303250909596fa88195010)（PR171）适配可执行工具与 stdio MCP 的已知服务器秘密默认屏蔽。复用现有 BashEnv/Env，Monitor 补传现有会话环境；Python 在执行边界过滤继承值，stdio 默认值先于明确配置合并。父进程保留动态 provider、超时与启动配置，HTTP/SSE 认证头维持现有合同。具体名称、明确覆盖和权限边界见 [安全策略](../SECURITY.md)。
- 依据同一作者的 [`84c05557`](https://github.com/LRTK-CODER/ARTEX/commit/84c055578145ab72fcf7a5ee3417b148d79c85d2)（PR161）适配 ZIP 流式上限、独占暂存文件、完整 metadata 替换与最小 smoke 环境。当前最大 v0.4.0 ZIP 约 15 MiB，压缩预算定为 128 MiB；保留 512 MiB 解压预算、HTTPS/代理、校验和、managed 安装限制与 Windows 文件命名。已有待应用版本先完成重启，暂存文件清理限定本次拥有的路径。文件访问使用 [Go CreateTemp](https://pkg.go.dev/os#CreateTemp)，读取边界使用 [io.LimitReader](https://pkg.go.dev/io#LimitReader)；跨文件发布沿用单进程顺序合同。
- 依据 lin9527ya 的 [`c6fddb17`](https://github.com/lin9527ya/BLADE/commit/c6fddb174682e2a00c4d5a7e57d664a0412b9976) 适配非空任务的 token 聚合和记录筛选。复用 usage 已有索引，在旧表补列后建立 records 的非 NULL 任务索引；保留 DB 空串同时匹配 NULL/空串的合同、字面值 `0`、独立复测与历史 usage 留存。真实 PG16 受控 fixture 的查询计划确认可使用索引，结果等价；实际部署收益取决于数据量与分布。索引创建采用既有启动迁移方式，大型账本升级应预留建索引时间和磁盘空间，参考 [PostgreSQL 部分索引](https://www.postgresql.org/docs/16/indexes-partial.html)。

三项来源均为 AGPL-3.0，并具有 initial `0ef85614` 的共同祖先；lin 仓库以同一 repository ID 从 ARTEX 改名为 BLADE。采用为适合当前架构的有限行为适配，保留上述作者归属；本地独立 TLS、文件、子进程与 PostgreSQL fixture 验证仅覆盖各自受控合同。

## 公司范围批量读取：2026-10-21

依据 lin9527ya 的 [`758eeddc`](https://github.com/lin9527ya/BLADE/commit/758eeddc3a3b9ed4d8e5b4216ce9c3f98d420460)（AGPL-3.0）适配 `ListCompanies`：先查询公司与资产数量，再按实际列出的 int64 公司 ID 批量读取范围。非空列表由 1+N 次 SQL 调用减少为两次；空公司列表保持一次查询及既有 `null`，公司没有范围时保持 `scope: []`。保留全部八个范围字段、公司名称与范围 ID 顺序、资产数量、nullable logo、负数及超过 int32 的公司 ID，以及数据库读取错误传播。

使用参数化的 [PostgreSQL ANY 数组比较](https://www.postgresql.org/docs/16/functions-comparisons.html#FUNCTIONS-COMPARISONS-ANY-SOME)，沿用当前表、索引与公开接口。真实 PG16 受控实验核对完整 JSON 和单连接执行；部署收益取决于公司数量、访问频率和数据库延迟。两次读取保持既有普通查询合同，不承诺同一数据库快照；范围、共享和资产归属语义沿用当前实现。

## 工具链与看板请求：2026-10-22

- 依据 [RuoJi6/ARTEX PR36](https://github.com/RuoJi6/ARTEX/pull/36) 的候选，按 [Go 官方安全公告](https://groups.google.com/g/golang-announce/c/66pojueaQek) 将根模块最低版本升级为 Go 1.26.10。该版本修复 CVE-2026-111943，对特定受损中间证书公钥执行验证限制；不是拒绝全部 eMudhra 证书。现有质量、原生包及发行工作流通过 `go-version-file` 读取该版本。已发布的安装包、二进制和镜像须重新构建交付后才能获得补丁；绕过证书验证的连接不受此项修复保护。
- 依据 lin9527ya / BLADE 的 [`1fc3f26f`](https://github.com/lin9527ya/BLADE/commit/1fc3f26fb387dbd8855bdd1f9a095aa29198d8ba) 移除看板中没有消费者的 `TokenTotal` 状态和每五秒 `tokenStats` 请求。其他页面的 API、看板的统计来源、刷新周期与 usage 窗口保持现有合同。该改进消除确定的无用请求，实际部署收益取决于看板访问量。

两项采用按当前架构独立适配，来源沿用 AGPL-3.0；保留来源仓库、作者与提议状态，不整体合并其历史。看板 usage 按视图加载、关停收尾以及暂停时长分别需要加载状态、生命周期和计时口径验收，继续作为独立候选。

## 本地镜像构建说明：2026-10-23

依据 jubeater 的 [RuoJi6/ARTEX PR37](https://github.com/RuoJi6/ARTEX/pull/37)（提交 [`30362063`](https://github.com/RuoJi6/ARTEX/commit/303620638f03c3df27afed82714bb10ddf698d62)，AGPL-3.0）适配 Dockerfile 顶部的本地准备命令：先创建 `server/webui/dist`，再将 `web/out/.` 的内容复制到其中。新检出目录可创建缺失的父目录，重复执行会更新同名文件并保持输出目录层级。复制沿用覆盖语义，已经移除的构建产物不会自动清理。

验证在隔离目录执行实际文件复制，覆盖父目录缺失和目标目录已存在两种情况，并检查更新后的文件内容与目录层级。验证范围仅为文档中的目录创建与复制命令；镜像构建步骤与生产镜像层保持现有行为，没有执行前端、Go 或 Docker 完整构建。

## 移动端设置与技能布局：2026-10-23

依据 xingchuan（[chu0119/ARTEX · `6488985a`](https://github.com/chu0119/ARTEX/commit/6488985afa45c91caab62dbace90a85eaa442bdf)，AGPL-3.0）的布局改进，适配当前五个页面：模型、Agent 和工具设置抽屉在手机端使用完整视口宽度，保留桌面宽度；技能目录在窄屏纵向排列，并按当前组件补充文件树独立滚动和编辑区最小高度；流量页标题与状态允许换行。来源独立导入历史的共同 Git 祖先未核实，仅改写现有页面的布局类；当前没有代理池页面，因此未引入对应来源页面。

本地合成数据界面在手机和桌面视口检查，不连接模型或真实业务 API。此项保持现有保存、认证、工具调用与状态逻辑；API 契约解析及技能标签属于其他候选功能，未随布局改动引入。

## 证据可见性与终止回执：2026-10-24

依据 RuochenPan / RC-CHN 的 [`055c06df`](https://github.com/RC-CHN/ARTEX/commit/055c06df40f2927c75302456c479b0ae4841f308)，在本任务与关联任务的两处概览中，仅在成功获得冷热图后隐藏已折叠成员；图读取失败时保留成员可见性。依据同一作者的 [`210a4a66`](https://github.com/RC-CHN/ARTEX/commit/210a4a66917c56db331e9826b6b70b58cc87f4e7)，将预算、轮次终止提示表述为实际写入以工具回执为准。两项来源沿用 AGPL-3.0，按当前组件作窄适配，保留当前终止状态、预算、权限和任务生命周期合同。

同时修复本项目实测及复查确认的事实混合输入丢失与目标证明写入错误：输入在写入前验证，证明边、目标状态与全部目标计数在单事务内提交。使用隔离 PostgreSQL 的真实数据库错误验证回滚与可见性，相关合同见[可追溯观察与结论](evidence-provenance.md)。这些保证不替代自然语言目标验收，也不构成模型或真实目标的端到端测试。

## 规划概览的完整计数：2026-10-25

依据 RuochenPan / RC-CHN 的 [`3a99ec0a`](https://github.com/RC-CHN/ARTEX/commit/3a99ec0abef771b1a49a9120177495259689bd1f)（AGPL-3.0）适配运行中意图的独立查询和概览完整计数。当前实现通过单条 SQL 的窗口计数，在筛选运行状态后限制列表长度，使列表与其总数来自同一查询快照；事实和发现总数复用已有 `Stats` 查询。查询失败保留未知状态和错误信息，规划提示说明读取与截断限制。保持当前来源授权、摘要折叠、目标证明事务和任务生命周期合同。

隔离 PostgreSQL 验证覆盖较早运行意图、超过 300 条运行意图、超过 1000 个事实及发现，以及真实 SQL 查询失败。验证针对存储、概览输出和提示构造，不代表模型或真实目标的端到端验收。

## 触发会话的用量归属：2026-10-26

依据 lin9527ya 的 [`34d19b4f`](https://github.com/lin9527ya/BLADE/commit/34d19b4fa18dcafb217962c447c9dc982e036440)（精确提交 LICENSE 为 AGPL-3.0）适配自动触发会话的任务、exploration 和 Agent 归属。流式与非流式调用共用归属解析，使用 [Go context 值](https://pkg.go.dev/context#WithValue)传递本次调用的元数据；计量上下文与工具授权上下文保持独立。单任务触发可计入对应任务；跨任务合并只保留已知 Agent，任务归属保持未知，不把整次调用分配给首个任务。既有历史记录不作推测回填。

明确归属任务的请求与响应正文在写入时锁定活动任务行，与删除及归档的任务锁协调。任务已不存在或已归档时跳过正文；删除选择保留正文时，已有记录仍然保留。历史 exploration 会话的兼容写入保持现有行为，轻量 usage 继续独立记录。此项保证正文写入与当前任务删除状态一致；独立触发队列没有纳入整个任务的停止、归档及恢复生命周期，同 ID 恢复后的旧调用也没有执行代际隔离。

真实 PostgreSQL 验证覆盖两种删除并发顺序、归档状态、保留正文选项、历史会话兼容和归档往返。真实 Norma provider 在已取消的 context 下验证流式、非流式及 pool 的错误记录路径；非零 token 仅用于真实数据库聚合输入测试。本轮没有调用模型或真实目标，未验证成功模型响应的用量。来源新增的轻量 usage SessionID 字段属于独立候选，未随本次归属适配增加数据库字段。

## 任务报告导航与会话用量诊断：2026-10-27

依据 RuoJi6 的 [PR43](https://github.com/RuoJi6/ARTEX/pull/43)（精确 head `0a327328f363eac9c1d1821e60c3aaa5e3ffe018`，AGPL-3.0）适配任务发现页的报告返回路径。原始报告、统一报告、成员与重复建议链接携带独立的任务返回标识；继承发现保留原有 `context_task` 和只读约束。任务页签由经过验证的 URL 参数控制，重新打开、前进和后退均按 URL 选择页签，切换页签保留其他查询参数。直接打开或全局来源的报告使用全局返回路径。来源的情报搜索部分未引入。

依据 lin9527ya 的 [`0067b820`](https://github.com/lin9527ya/BLADE/commit/0067b820431a91e7dc1613186fab6ce9006f0f16)（精确提交 LICENSE 为 AGPL-3.0）保存轻量账本的会话标识，并按当前管理员认证与归档契约独立增加任务级诊断接口。流式、非流式和 pool 调用保留现有任务归属与正文生命周期检查。接口返回同一只读快照中的总数和有界分页记录；旧会话未知值、保留历史及归档行为见[诊断说明](llm-usage.md)。来源的冷启动和缓存未命中推断没有采用。

两项来源的作者、精确许可证和最新来源 head 的祖先关系已核对；适配保留本项目的授权和生命周期边界。隔离 PostgreSQL 验证迁移、分页、完整认证链路及新旧归档字段；真实 Norma 取消调用验证会话记录路径。当前应用在真实隔离数据库上验收任务、继承、全局、重复建议及浏览器历史导航。本轮没有调用模型或真实目标。

## 工具触发配对与流式计量：2026-10-28

依据 sharenjun 的 [`5ce2fc9d`](https://github.com/sharenjun/ARTEX-main/commit/5ce2fc9d670180711a577ad07baca755a5922691)（精确提交许可证为 AGPL-3.0）适配两项正确性修复。来源为此前观察 head 的单提交扩展，具体作者、许可证和查询证据保留于项目外监测记录。

工具触发查询按 exploration、调用 ID、工具、工作进程、节点和主会话段，选择结果之前最近的一条调用入参。真实 PostgreSQL 复现了 13 条结果被展开为 25 个事件；单一前序配对消除该查询的行数放大，未配对的结果及错误输出继续保留。查询使用现有索引。对于同一范围内重叠复用相同 ID 的调用，最近前序规则仍有归属歧义；现有游标提交顺序语义保持不变。

Anthropic 流的累计用量快照转换为有符号差值，供现有加法消费者合并。重复输出快照不再重复累加，后续输入和缓存修正、明确零值与省略字段分别处理。每次流迭代持有独立状态，非流式行为和起始输出兼容策略保持不变，见 [Norma 补丁记录](../third_party/norma/PATCHES.md)。生产解码器与 accumulator 的协议输入回归验证该转换；本轮未调用真实模型或安全测试目标，也不据此推断实际结算费用。

## 工具授权失败与活动流补偿：2026-10-29

依据 hexsen929 的 [PR6](https://github.com/hexsen929/ARTEX/pull/6) 中 [`6634f6aa`](https://github.com/hexsen929/ARTEX/commit/6634f6aa8df3c2835ca414fc7d28ed933f114bd2)（精确提交许可证为 AGPL-3.0）适配工具装配的授权失败处理。目录读取错误经明确的错误返回贯穿四类运行入口，在模型会话及 planner 预备压缩开始前停止运行。底层原因保留在错误链中，对外提示使用固定说明；空工具集合显式保留。实际 PostgreSQL 故障验证覆盖默认禁止的 `goal_met`、停用的 `record_fact` 与四个 nil-provider 入口。原有 MCP 审批、撤销和可选服务降级继续使用已有契约。

依据 lin9527ya / BLADE 的 [`30ff2ac7`](https://github.com/lin9527ya/BLADE/commit/30ff2ac7a6fb18927d162ab94435845bd45319fb)（精确提交许可证为 AGPL-3.0）中的溢出恢复线索，在现有互斥锁内立即移除并关闭缓冲已满的活动订阅。该订阅读完排队前缀后结束连接，后续发布无法推进其游标；客户端按最后事件 ID 从数据库补取，遵循 [EventSource 重连与 Last-Event-ID](https://html.spec.whatwg.org/multipage/server-sent-events.html#the-last-event-id-header) 的现有契约。健康订阅继续接收，取消订阅保持幂等。

实际广播器基线复现了丢失 ID 257 后发送 ID 258 的行为。修复后的并发 race 测试验证关闭顺序；真实 PostgreSQL 与 HTTP SSE 的组合回归补取 544 条记录，跨过 500 条分页边界。该验证组合了确定的通道溢出与实际 HTTP 补偿，未通过慢 TCP 读者在 handler 内诱发溢出；数据库提交和并发发布的排序、阻塞写入时限仍沿用既有行为。本轮未调用模型或安全测试目标。

## 检查点恢复与复测报告返回：2026-10-30

依据 hexsen929 的 [PR5](https://github.com/hexsen929/ARTEX/pull/5) 中 [`f4d6411e`](https://github.com/hexsen929/ARTEX/commit/f4d6411e04998a5a47fac5eacf51b3e6b90933ab)（精确提交许可证为 AGPL-3.0）适配检查点保存重试。每个父级保存失败后按 1、2、4、8、16、30 秒间隔重试，后续保持 30 秒；新快照合并为最新内容并保留失败时间表。数据库修复后无需重新发布快照即可恢复保存。归档排空绕过等待时间，立即尝试对应任务的保存；保存失败继续阻止归档，成功后将检查点纳入归档。日志记录父级、错误类型或 SQLSTATE 与重试间隔。

周期刷新遵循重试时间，退出时保留一次强制尝试。当前保存仍在同一互斥锁内串行执行，单次数据库超时保持 3 秒；未保存内容仍在进程内存中，生产退出流程尚未等待检查点循环结束。真实 PostgreSQL 的触发器、sequence 与行锁验证错误恢复、最新版本合并、父级删除、超时、取消以及实际归档的拒绝、恢复与内容。

补齐现有任务报告导航：复测页打开的原始报告、统一报告、成员及重复建议携带经过验证的任务与页签，返回原任务的复测页。旧链接继续默认返回发现页，全局来源返回全局列表；`context_task` 保持独立的访问上下文。统一报告缺少 ID 时显示可操作的返回提示，不启动查询或轮询。

真实应用与隔离 PostgreSQL 的浏览器验收覆盖复测返回、成员及重复建议链接、继承报告只读状态、浏览器前进后退，以及中英文缺少 ID 的显示和请求行为。本轮未调用模型或安全测试目标。

## 证据文件与图摘要的完整性：2026-10-31

依据 xingchuan / chu0119 的 [`11e0f0b2`](https://github.com/chu0119/ARTEX/commit/11e0f0b2ed43dc9a673ef7c2e892150a93635a5d)（精确提交许可证为 AGPL-3.0）适配新证据正文的目录同步。Go 在 Windows 上以只读方式打开目录，而 [FlushFileBuffers](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-flushfilebuffers) 要求写权限。当前实现继续验证目录存在、类型与关闭结果，Windows 跳过该目录刷新，其他平台保留原有目录同步。正文的长度、SHA-256、文件同步、关闭、重命名与既有内容校验继续在元数据提交前完成。

现有六个平台的原生任务增加直接调用生产存储函数的真实文件回归，覆盖新正文、空正文、重复保存、长度与哈希错误、损坏内容、路径错误及临时文件清理。PostgreSQL 回归继续覆盖绑定、删除和归档事务。Windows 原生文件测试与 PostgreSQL 集成测试分别保留其验证范围；文件发布的掉电持久性仍取决于操作系统和文件系统，未据此增加 NTFS 持久性保证。

依据 MythHack 在 [RuoJi6 PR99](https://github.com/RuoJi6/ARTEX/pull/99) 的 [`74d54022`](https://github.com/MythHack/ARTEX/commit/74d54022c272d0452d4bbc41f44a2b316dcc2205) 适配图摘要验收；来源 PR 头部 `78075a9aff7de0ab0f3b074397f262b995ffc278` 的许可证确认为 AGPL-3.0。压缩结果以 `max_tokens` 结束时拒绝提交摘要正文，成员覆盖关系沿用已有失败处理；普通完成仍使用原有正文提取、去空白和空值拒绝。压缩预算、分组大小与既有取消、事务处理保持现有契约。

摘要回归使用明确声明的 Message 与停止原因输入直接执行生产验收函数，并检查错误不会被识别为上下文溢出或额度耗尽。此项验证覆盖结果接收策略；本轮未调用模型或安全测试目标。

## 任务统计与报告完整性：2026-11-01

依据 Agrman / Xiaobocai08 在 [RuoJi6 PR104](https://github.com/RuoJi6/ARTEX/pull/104) 的 [`66f94bc3`](https://github.com/Xiaobocai08/ARTEX/commit/66f94bc32c73597918d970edf5cc17fea7c098f7)（精确提交许可证为 AGPL-3.0）适配任务计数与完整 Markdown 报告。任务节点、运行中及待领意图、目标总数与已满足目标按种类和状态一次聚合，任务详情及规则模式摘要使用数据库计数。所改任务查询失败时明确返回错误；原有全局资产统计的可选字段行为保持不变。

报告用一条查询读取当前任务的全部发现节点，保留所有既有发现状态，事实及继承任务的发现仍不进入该报告。全局资产总数使用聚合查询，保留原有六种资产类型及正数显示规则。发现集合遵循 [PostgreSQL 单条 SELECT 的快照语义](https://www.postgresql.org/docs/16/transaction-iso.html#XACT-READ-COMMITTED)，资产另行聚合；两者不构成全库同一时刻的快照。报告仍在内存中生成，空间消耗随发现数量增长。

真实 PostgreSQL 与完整认证 HTTP 路径验证超过原上限的发现、意图和目标、任务与继承范围及真实查询错误；存储读取另行验证取消传播。查询失败在报告正文开始前返回；规则模式摘要明确提示读取失败。此次适配保留现有渲染、任务生命周期及认证流程，未引入来源的界面分页部分，也未调用模型或安全测试目标。

## 内嵌前端的版本化资源缓存：2026-11-02

依据 xingchuan / chu0119 的 [`599f088a`](https://github.com/chu0119/ARTEX/commit/599f088aa918c6a54b4c281442bb8e88d1a50a8d)（精确提交许可证为 AGPL-3.0）适配内嵌界面的 HTTP 缓存。真实、精确匹配的 `_next/static/` 版本化静态文件，仅在 GET/HEAD 的 200、206 或 304 响应使用一年期 public immutable 缓存；HTML 与 service-worker 路径保持重新验证。页面入口、SPA 回退、重定向、错误及其他方法响应均使用 `no-cache`，缓存决策在实际状态提交时完成。

保持现有 `ServeFileFS` 路由、路径检查、HEAD、范围及条件请求行为，未改动 API 或认证缓存。回归用真实 Next.js 静态导出文件与生产处理器执行 HTTP 请求，现有六个平台原生任务配置为运行同一组带 `embedui` 标签的测试。生成导出未包含 service-worker 文件，该排除分支按源码审阅确认；此次未增加 ETag，也未调用模型或安全测试目标。

## OpenAI 兼容工具签名与并行流：2026-11-03

从 jiwoochris/artex-global 的 [PR56](https://github.com/jiwoochris/artex-global/pull/56) 发现协议兼容缺口，按 heonjinjeong 的 [`6a8abc7`](https://github.com/Autumn-27/norma/commit/6a8abc786c2f8c25b19505cb7c411cc6fdc9a90a) 与 Autumn-27 的 [`6fce368`](https://github.com/Autumn-27/norma/commit/6fce368e13f3206510a4540f5104c1969f211ae4)、[`a6254c4`](https://github.com/Autumn-27/norma/commit/a6254c4bec2cec97ded34f1938224ed9e6d7b67e) 适配当前保留的 Norma 源码。上述源码采用 Apache-2.0，精确版本与归属见 [PATCHES.md](../third_party/norma/PATCHES.md)。

OpenAI 兼容接口返回的工具 thought signature 随对应调用保存、序列化和重放。并行流按显式工具索引组装参数，索引零、交错参数及早到、迟到签名均有独立处理。签名元数据保持工具输入开放，带索引工具在流成功完成后执行。中断时保留诊断并清除未执行调用的重放内容，应用重试窗口按实际输出判定。

Anthropic 请求使用清理过 Gemini 工具字段的副本。NOA 保留原参数对应的签名，参数被改写时清除失配签名。协议、流式生命周期和历史往返回归使用生产实现，继续执行既有累计 usage 回归。真实 Gemini 服务验收仍待具备对应测试条件后完成。

## 检查点 JSONB 的 Unicode 兼容：2026-11-04

依据 hexsen929 的 [PR12](https://github.com/hexsen929/ARTEX/pull/12) 中 [`83350ded`](https://github.com/hexsen929/ARTEX/commit/83350dedfd7ce44a09cf5e2856936ad05427f3f9)（精确提交许可证为 AGPL-3.0）适配现有 JSONB 写入清理。捕获的工具参数可以通过 `json.RawMessage` 保留孤立的 UTF-16 代理项转义；[PostgreSQL JSON 类型](https://www.postgresql.org/docs/16/datatype-json.html)要求代理项正确配对，此类内容会导致检查点保存失败。

清理函数在数据库写入边界将孤立代理项替换为 U+FFFD，继续移除 NUL，并保留原始相邻的合法代理对和字面反斜线。输入切片保持不变；清理过程保留数值词法、重复键及其他 JSON 字节，JSONB 存储仍遵循数据库自身的规范化规则。运行中的模型参数继续使用原始内容，恢复后的快照使用可存储的替换字符。此次适配仅涉及 Unicode 清理及其存储回归，任务删除、检查点重试及事务契约沿用现有实现。

隔离 PostgreSQL 16.14 实际复现原始转义的 `22P02` 错误，并通过生产 `CloneRequest`、`SaveSideSnapshot` 和 `SideSnapshot` 验证保存与恢复、精确整数与小数、合法代理对及原始请求保持不变。完整数据库 race 测试通过；此次未调用模型或安全测试目标。

## 模型凭据的目标绑定：2026-11-05

依据 GRAB Racem / BaaRai 的 [PR142](https://github.com/BaaRai/ARTEX/pull/142) 中 [`334f6fdd`](https://github.com/BaaRai/ARTEX/commit/334f6fdddc7488b774dd6e005f41e7cd0481c497)（精确提交许可证为 AGPL-3.0）适配管理员连接测试与模型发现。复用已存 Key 时核对实际认证族与完整 API 基路径；显式输入的 Key 保持最高优先级，会话头名称沿用独立的配置回退。OpenAI 的两种接口共享认证族，Anthropic 单独匹配。目标不匹配且缺少显式 Key 时，在模型调用前返回可操作的提示。

复用当前 Norma 源码的实际 URL 解析，统一环境变量、公开默认地址及显式目标。模型发现的空地址使用同一规则，保留两种 OpenAI 完整端点地址和 Anthropic 兼容服务的同源模型列表回退。模型请求复用现有同源重定向策略，按照 [Go HTTP Client 的 CheckRedirect 契约](https://pkg.go.dev/net/http#Client)在转发请求前保护认证头与自定义会话头；需要跨源跳转的网关应直接填写最终地址。

上述接口要求管理员认证，管理员本已能够修改配置目标并保留 Key。这项适配减少配置编辑中的误发送，并维持现有管理员权限边界。此次未调用真实模型或安全测试目标。

真实 PostgreSQL 18.4 验证已存配置的读取及两条实际处理器的目标拒绝；合法请求通过预取消上下文验证继续进入请求路径。生产解析函数与实际 HTTP 客户端回调覆盖有效端口、完整路径、环境默认值、Key 优先级及重定向限制。agent、server 和保留的 Norma 模块 race 测试通过，最终模型列表回退修正另通过聚焦 race 回归。

另依据 [RuoJi6/ARTEX issue117](https://github.com/RuoJi6/ARTEX/issues/117) 核对新检出的源码构建步骤：README 的首次构建和更新命令均先创建 `server/webui/dist`，再复制 `web/out/.` 的内容，与现有 Dockerfile 指引保持一致。新检出目录可创建缺失的父目录，重复执行维持同一输出层级；生成文件仍按已有 Git ignore 规则处理。

## 容器私有认证状态持久化：2026-11-06

依据 BaaRai 的 [PR149](https://github.com/BaaRai/ARTEX/pull/149) 中 [`65bdc5d7`](https://github.com/BaaRai/ARTEX/commit/65bdc5d73cee4e5576fff18ce2c5e1f503737bd3)（精确提交许可证为 AGPL-3.0）适配独立认证目录。`ARTEX_AUTH_DIR` 同时承载基础密钥与首次设置交付文件；未设置时保留原生和便携默认路径。标准与离线 Compose 将 `/app/auth` 独立绑定到宿主 `auth/`，与可浏览的数据目录分开。

入口显式传入旧程序目录，存储函数继续使用现有原子、不可覆盖的私有文件发布。目标优先于显式旧程序目录及旧数据目录；无效的首个迁移来源继续拒绝启动。已有目标仅清理已经确认同 key 的旧副本，清理失败会在重启时继续拒绝启动；不同或无法确认的旧凭据保持不变。目录检查覆盖实际工作区和现有符号链接别名，原有初始化所有权、密码哈希绑定及并发发布机制保持现有契约。

历史容器的写入层在移除后无法由新容器恢复。需要保留会话时，应在重建前按实际路径迁移旧密钥，操作说明见 README；此次代码适配未操作已有部署、配置或凭据。离线包沿用已发布镜像，旧镜像的验证范围仍按其实际能力记录。

真实文件系统回归覆盖优先级、无效来源、并发发布、清理失败后的重试，以及大小写别名和 hardlink 对当前密钥的保护；密码哈希变化继续撤销原会话。独立 Alpine 容器运行最终源码构建的真实后端与 PostgreSQL 17.11，23 项验收覆盖两次容器重建、密钥与初始化交付文件保持、Cookie/Bearer 会话延续、改密撤销，以及工作区读取隔离和不安全目录拒绝。该验收限定后端与持久化挂载契约；完整生产镜像由 CI 构建检查，历史离线镜像另按其实际版本验证。PostgreSQL 健康检查使用 TCP，保持与应用连接方式一致。

## Go 1.27 的 JSON v2 引擎

根模块与两个保留的 Go 模块统一要求 Go 1.27.3。按照 [Go 1.27 发布说明](https://go.dev/doc/go1.27)，现有 `encoding/json` 调用默认使用 v2 实现，同时保留 v1 API 兼容语义。模型 token 字段的互斥省略、原始 JSON 输入、数值精度、检查点清理、归档形状及鉴权正文边界继续由原有协议与回归约束。直接采用 v2 API 的严格默认语义属于独立迁移，不包含在本次工具链切换中。

质量、原生包、发行和 CodeQL 的 Go 任务采用同一最低工具链。Go 1.27 要求 macOS 13+，PKG 约束、应用包元信息与安装说明同步为 13.0。依赖版本、replace 路径、校验和与上游源文件原始清单保留，模块元数据调整在对应补丁说明中记录。已发布包仍按各自构建版本运行，新工具链需要重新构建交付后生效。

本地通过全部根模块 package 的 race 回归，每个 package 使用独立 PostgreSQL 数据库，沿用真实模型专用用例的既有跳过条件；两个保留模块的完整 race 回归也通过。另校验三个模块实际选择 Go 1.27.3 与 v2 标准库实现、脚本语法和 macOS plist。既有完整 CI 与六平台原生生命周期保持原有校验范围。

## 运行时纵深防御、供应链固定与运维可靠性：2026-12-02

以本仓库 `4e99fe78`（`v0.5.0`）为基线，结合第 59 轮增量巡检与架构审查适配下列改动（AGPL-3.0 来源沿用原仓库许可，Norma 与 `go-mitmproxy` 补丁保留对应 Apache-2.0 / MIT 边界，不整体引入外部 fork 的产品配置重写、全局限流重设计或无关 UI/功能分支）：

- **路径锚定与文件句柄隔离（[BaaRai/ARTEX PR #727](https://github.com/BaaRai/ARTEX/pull/727)、[PR #769](https://github.com/BaaRai/ARTEX/pull/769)，作者 BaaRai，AGPL-3.0）**：
  - `server/task_archive_package.go`：归档打包与恢复日志补充 `dataDir`、结构化阶段/恢复日志校验（拒绝包含 `..`、空段或绝对路径片段的条目及非法 `task_id`），并在迁移与回滚阶段锚定于 `os.OpenRoot(dataDir)` 之内。
  - `server/workspace.go`：统一 `workspaceDeniedPrefixes`（保留 `traffic/_ca`、`_index`、`_blobs`、`_delete_staging` 与 `archives` 目录拒绝），在工作区读取与下载打开文件前先以 `OpenRegular` 拒绝符号链接与非普通文件（如 FIFO），避免阻塞服务端处理器。
  - `traffic/ca.go`、`traffic/cakey_unix.go`、`traffic/cakey_other.go`、`traffic/traffic.go`：在 `traffic.Open` 初始化与写入前校验目录和文件均非符号链接或硬链接，改为在内存生成 CA 并经由 `os.OpenRoot` 直接以 `0600` 创建私钥、以 `NewCaFunc` 注入 `go-mitmproxy`，同时通过打开文件描述符限制旧私钥权限。
- **HTTP/LLM SSRF 与跨主机连接隔离（[BaaRai/ARTEX PR #727](https://github.com/BaaRai/ARTEX/pull/727)，作者 BaaRai，AGPL-3.0）**：
  - `internal/httpsecurity/ssrf.go`、`mcphttp/ssrf.go`、`agent/provider.go`、`server/server.go`、`server/server_mgmt.go`：抽取共享的 `ValidateSafeEndpointURL` / `CheckDialAddress` / `NewSafeTransport` 拨号前检查，覆盖 `testLLM` 与 `pgListModels` 及可选代理，阻断云元数据（`169.254.169.254`、`168.63.129.16`、`100.100.100.200`、`fd00:ec2::254`）、链路本地、多播、未指定与 NAT64 地址以及非显式回环域名的 DNS 重绑定，同时保留本地显式 `localhost`/`127.0.0.1` 网关及 `ARTEX_MCP_ALLOW_LOCAL=1` 的受控放行和 `SameOriginRedirect` 策略。
  - `traffic/traffic.go`（`Sink.Requestheaders` / `otherUpstream`）：对同一代理 keep-alive 客户端连接切向不同明文 HTTP `host:port` 的请求设置 `f.UseSeparateClient = true`，避免 Cookie 与认证头跨上游套接字错发。
- **工具拦截解包、自定工具测试门禁与报告归属（[BaaRai/ARTEX PR #727](https://github.com/BaaRai/ARTEX/pull/727)、[PR #738](https://github.com/BaaRai/ARTEX/pull/738)、[PR #740](https://github.com/BaaRai/ARTEX/pull/740)、[lucas45529/ARTEX `b471126a`](https://github.com/lucas45529/ARTEX/commit/b471126a)，作者 BaaRai、lucas45529，AGPL-3.0）**：
  - `intercept/intercept.go`、`guard/guard.go`：解包 `ExecuteExtraTool` 延迟工具调用，同时对封装层与内层目标/入参评估规则并取更严决策；为 `Interceptor.Judge`/`Log` 补充空库保护。
  - `server/customtool.go`：`pgTestCustomTool` 执行测试前按实际渲染内容经过 `intercept` 规则与审计记录；命令行工具模板新增逐参数 shell 单引号安全转义（`{argv}`）；`server/orchestration.go` 中 `update_finding_report` 增加 `findingReportWritableByCaller`，禁止任务上下文覆盖其他任务或只读继承漏洞的报告。
  - `db/db.go`、`db/asset_intercept_match.go`：扩充 `[内置] 递归强制删除 rm -rf` 与 `[内置] 破坏性系统命令` 模式并新增幂等 `v4` 迁移（仅升级未自定义的原规则）；新增 `CanonicalInterceptIP` 规范化 `exact_ip`、大小写无关 `fuzzy_ip` 及基于 `x/net/idna` 的 Punycode/Unicode 等价域名匹配。
- **DNS 解析去硬编码与工具链供应链锁定（[BaaRai/ARTEX PR #760](https://github.com/BaaRai/ARTEX/pull/760)、[PR #763](https://github.com/BaaRai/ARTEX/pull/763)、[klinux/artex-norma PR #1](https://github.com/klinux/artex-norma/pull/1)，作者 BaaRai、klinux，AGPL-3.0 / Apache-2.0）**：
  - `enrich/enrich.go`：移除对 `dnsx.DefaultResolvers` 公共 DNS 的默认外发回退，改为读取 `ARTEX_DNS_RESOLVERS`（支持 `off`/`none`/`disabled`、手动列表或默认 `auto` 解析 `/etc/resolv.conf`），无可用解析器时故障闭环停用后台 DNS。
  - `third_party/norma/tool/ripgrep.go`（详见 [Norma 补丁说明](../third_party/norma/PATCHES.md)）与 `skills/playwright-cli/SKILL.md`、`skills/api-recon/SKILL.md`：Norma ripgrep 自动安装改为 `NORMA_RIPGREP_INSTALL=1` 显式启用并固定 `@vscode/ripgrep@1.15.9`；技能说明固定 `@playwright/cli@0.1.22` 与 `npm ci --ignore-scripts`。
- **运维脚本与结构化门禁（[BaaRai/ARTEX PR #735](https://github.com/BaaRai/ARTEX/pull/735)、[PR #751](https://github.com/BaaRai/ARTEX/pull/751)、[RuoJi6/ARTEX PR #219](https://github.com/RuoJi6/ARTEX/pull/219)，作者 BaaRai、RuoJi6，AGPL-3.0）**：
  - `start.sh` 改用后台 `sleep "$delay" &` + `wait`，使崩溃退避等待期间可被 `SIGTERM`/`SIGINT` 即时中断退出；`install.sh`、`update.sh`、`reset-password.sh` 统一支持 `docker compose` 与 `docker-compose` 并预先创建 `server/webui`。
  - 结构化回归门禁：`server/structural_invariants_test.go` 新增 `TestSQLRowsCheckedForErr` 与 `TestRemoteMCPLogErrorsQuoted`；`scripts/test_ci_helpers.py` 新增 `start.sh` 退避中断、技能依赖固定与运维脚本契约测试。

未吸纳项维持明确拒绝边界：`RuoJi6#213`（`goalsReady`）已由 `server/goals.go` 的 `bootstrapping` 与 `QueueMode=="bootstrap"` 覆盖；`alanfeng99/ARTEX#1` 将删除路径正则放宽为字面 `https?://` 会漏掉变量拼接路径，故不采用。以上新增隔离测试覆盖各自合成/本地夹具，不代表外部生产集群或真实大模型端到端验收。
