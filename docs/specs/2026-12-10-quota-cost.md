---
title: 额度与费用补强（规格 ① / 4）
status: done
created: 2026-12-10
project: code-speed
---

# 额度与费用补强（规格 ① / 4）

> 一句话需求：从竞品调研里挑出不侵入会话、不含多机与自动化的功能来做；本份是“额度与费用”主题。另外三份：② 速度与质量、③ 界面形态、④ 分享与导出。

## 1. 现状与定位
- 项目定位：code-speed 是常驻菜单栏/托盘的桌面应用（Go + WebView），只读各编码 agent 的本地日志，显示速度、用量、费用和额度。
- 为什么做：额度只看“现在”，看不到过去每个 5 小时窗口用得怎样；费用只有自己按 token 估的一个口径，无法和工具自己记的费用、厂商账单对上；Claude 缓存什么时候失效看不到；折扣不能按时间段生效；项目名是长路径。

相关现有功能：
| 功能 | 位置 | 现在怎么工作 | 与本需求的关系 |
|---|---|---|---|
| 额度历史 | `internal/engine/quota_history.go`、`index.html#quota-history` | 每个额度窗口按 5 分钟采样 used%，留 31 天；弹窗显示当前周期曲线和用完预测 | 扩展：加「过去的窗口」列表（FR-1） |
| 按小时历史 | `internal/engine/history.go`（`d.hours`） | 每天按工具、按小时存 token 和费用 | 复用：算每个窗口内的 token/费用 |
| 额度提醒 | `internal/alerts/alerts.go`、`settings.Alerts` | quota/pace/budget/cost-jump/peak 五类，每窗口/每天只提醒一次 | 扩展：新增 `expiring` 一类（FR-3） |
| 价格倍率 | `internal/pricing/custom.go` `Multipliers` | 按工具或 provider 一个固定倍率，无时间段 | 扩展：倍率可带生效时间段（FR-4） |
| 价格表 | `internal/pricing/pricing.go` | 已支持 `periods`（按日期换价）、`offPeak`（峰谷）、`fast` | 复用，峰谷计价已有，不再做 |
| 模型别名 | `custom.go` `aliases`、`binding.go` | 自定义模型别名；未识别模型绑定到已知模型 | 已有，不再做 |
| 重新计价 | `internal/engine/reprice.go` | 按所选时段用当前价格重算归档费用 | 复用：切换成本口径后重算（FR-5） |
| 活跃会话 | `usage.AgentState`、`app.js` 概览 | 显示阶段、模型、上下文占用、`LastLineMs` | 扩展：缓存倒计时（FR-2） |
| 按项目统计 | `engine/period.go` `ByProject` | 项目名取日志里的路径 | 扩展：别名显示（FR-7） |
| WorkBuddy 数据源 | `internal/source/workbuddy` | 读 `~/.workbuddy`、`~/.workbuddy-ai` 下 CodeBuddy Code CLI 写的 JSONL | 复用：加 `~/.codebuddy`（FR-8） |

## 2. 对标参考
| 产品 | 做法 | 借鉴 | 不采用 |
|---|---|---|---|
| ccusage `blocks` | 按 5 小时计费窗口分组，含剩余、预测、空闲间隔 | 窗口列表 + 空闲间隔 | 从 token 自行推断窗口边界（我们有官方 `resetsAt`） |
| ccusage cost modes | auto / calculate / display 三种口径 | 三选一 | — |
| token-monitor、token-meter | 按缓存档位（5m/1h）显示剩余时间 | 倒计时 | token-meter 的“recorded/documented”双来源说明，过细 |
| openusage | 快过期而没用完的额度提醒 | 提醒 | — |
| token-meter discounts | 按价目表、渠道、时间区间生效的合同折扣 | 时间区间 | 按价目表版本区分 |
| agentsview | 导入厂商用量 CSV、模型别名 | CSV 对账 | 用 CSV 覆盖本地数据 |

结论：全部长在现有的额度历史、价格、提醒、统计模块上，不新增页面。

## 3. 目标与非目标
目标：
- G1 能看到过去每个 5 小时窗口用了多少、花了多少、何时闲置。
- G2 费用口径可选，并能和官方账单对账。
- G3 Claude 会话的缓存剩余时间可见；快过期的额度没用完时有提醒。

非目标（本版不做）：
- 账号相关（凭据失效、多账号、合并卡片）——已整体放弃。
- 峰谷计价、模型别名——已有。
- 用账单数据覆盖本地估算；自动从厂商 API 拉账单（联网）。
- 缓存过期桌面通知、悬浮球上的缓存环。

## 4. 用户与场景
- 用户：同时用多个编码 agent、关心订阅额度和 API 成本的开发者。
- 主流程：
  1. 概览点额度 → 额度历史弹窗，下方看到过去的 5 小时窗口列表。
  2. 概览活跃会话行看到「缓存 3:12」，决定是否赶在失效前继续。
  3. 月底从 Anthropic Console 导出 CSV → 设置 › 价格 › 导入账单 → 看到按天按模型的差额 → 一键把差额换算成倍率。

## 5. 功能需求

### FR-1 过去的 5 小时窗口
- 描述：额度历史弹窗中，`windowMinutes == 300` 的序列下方列出最近的窗口。
- 规则：
  - 窗口边界取采样里的 `resetsAtMs`（结束）减 300 分钟（开始）；同一个 `resetsAtMs` 的采样属于同一窗口。
  - 每行：开始–结束时间、峰值 used%、该工具在窗口内的 token 和费用（取按小时历史，首尾不满一小时按小时整体计入，标注“约”）、是否触顶（`Reached`）。
  - 相邻窗口之间若有 ≥1 小时没有窗口，插一行「空闲 N 小时」。
  - 最多显示 31 天（与采样保留一致），默认最近 20 行，可展开。
  - 现有额度历史在新周期开始时会丢掉上一周期的采样，所以从本版起在换周期时保存一条摘要（`QuotaSeries.Past`）；升级前的周期没有记录。
  - 间隔里如果按小时历史有用量（`gapTokens > 0`），显示「无额度记录」而不是「空闲」（app 没开时也会这样）。
- 验收：
  - [x] Given 有 3 个已结束的 Claude 5h 窗口采样 When 打开额度历史 Then 列表按时间倒序显示 3 行，各行峰值等于该窗口采样的最大 used%
  - [x] Given 两窗口之间隔了 4 小时 Then 中间有一行「空闲 4 小时」
  - [x] Given 只有 7 天窗口的序列 Then 也显示该列表，日期列只显示日期；提前重置的窗口在下一期开始处结束并标「提前」（开发中改：Codex 周额度常提前重置，过去的周窗口同样有用）

### FR-2 Claude 缓存倒计时
- 描述：概览活跃会话行显示提示缓存剩余时间。
- 规则：
  - 仅对最近一次请求有缓存读或写的会话显示（`CachedInput > 0 || CacheWrite > 0`）。
  - 档位：最近一次请求 `CacheWrite1h > 0` 为 1 小时，否则 5 分钟；到期时间 = 最近一次请求 `EndMs` + 档位。
  - 显示 `缓存 m:ss`（1h 档 `缓存 mm 分`），剩余 <60 秒标为警示色，过期后显示「缓存已过期」灰色；随活跃会话行一起消失（现有规则：最后一行日志超过 10 分钟不再列出）。
  - 只对写过缓存（`CacheWrite > 0`）的会话计算：自动缓存的服务商（只有缓存读）不说明保留多久，不显示。
  - 生成中（`Phase` 为生成）不显示倒计时。
  - 适用于所有写 Anthropic 缓存字段的工具，不限 Claude Code。
- 验收：
  - [x] Given 会话最近请求 12:00:00 结束、无 1h 写入 When 12:03:00 Then 显示「缓存 2:00」
  - [x] Given 最近请求有 `CacheWrite1h` When 12:30 Then 显示「缓存 30 分」
  - [x] Given 最近请求无缓存字段 Then 不显示

### FR-3 额度将过期未用完提醒
- 描述：新提醒类型 `expiring`，默认关闭。
- 规则：窗口时长 ≥ 1 天（如 7 天）的额度，距离重置 ≤ 24 小时且剩余 ≥ 设定值（默认 40%）时提醒一次；每个窗口（`resetsAtMs`）只提醒一次。额度数据过期（`QuotaStale`）不提醒。
- 验收：
  - [x] Given Codex 周额度用了 50%、20 小时后重置、阈值 40% When 刷新 Then 收到一条提醒，之后同一窗口不再提醒
  - [x] Given 5 小时窗口 Then 永不触发

### FR-4 倍率生效时间段
- 描述：价格倍率可以带 `from`/`to`，同一工具可有多段。
- 规则：按请求 `EndMs` 匹配；时间段不重叠，重叠时报错拒绝保存；无时间段的条目视为全时段，作为兜底。原有 `{"claude-code": 0.3}` 写法继续有效。修改后提示“仅影响新数据，可用重新计价应用到历史”。
- 验收：
  - [x] Given claude-code 倍率 0.5 自 2026-12-01 起、兜底 1.0 When 11-30 和 12-01 各一条请求 Then 费用分别 ×1.0 和 ×0.5
  - [x] Given 两段重叠 When 保存 Then 拒绝并指出冲突段

### FR-5 成本口径三选一
- 描述：设置 › 价格新增「费用口径」：按 token 计算（默认）/ 有记录用记录 / 只用记录。
- 规则：
  - 解析器把工具日志里记的费用读到 `RecordedUSD`（Pi/Oh My Pi、Cline/Roo/Kilo、OpenCode，以实际字段为准，见 §11）。
  - 历史聚合同时累加 `CostUSD` 和 `RecordedUSD`，并记 `RecordedN`（有记录的请求数），切换口径时直接换算，不重读日志。
  - 「只用记录」下无记录的请求费用为 0，统计页提示“N 条请求无记录费用”。
  - 请求明细同时显示两个数和差额。
  - 已有的旧历史没有 `RecordedUSD`，切换后提示可用重新计价补算（重读日志）。
- 验收：
  - [x] Given Pi 请求记录 $0.12、按 token 算 $0.10 When 口径为「有记录用记录」 Then 统计按 $0.12；明细显示 $0.10 / $0.12 / +$0.02
  - [x] Given Claude Code 请求（无记录） When「有记录用记录」 Then 仍按 token 计算

### FR-6 账单 CSV 对账
- 描述：设置 › 价格 › 「导入账单」，选 CSV，生成对账表。
- 规则：
  - 首版支持 Anthropic Console 和 OpenAI 的用量/费用导出格式（按表头识别），其他格式提示不支持。
  - 对账表按 日期 × 模型：账单费用、code-speed 估算、差额、差额%；合计行。对比范围仅限 provider 匹配的工具（Anthropic → 用 Anthropic 模型的请求）。
  - 账单模型名经现有别名/绑定归一后再匹配，匹配不上的单列「未匹配」。
  - 「换算成倍率」：用合计账单 / 合计估算得出倍率，带账单的起止日期，写入 FR-4 的时间段倍率（用户确认后）。
  - 导入的账单存 `bills/` 目录，可删除；不改历史数据。
- 验收：
  - [x] Given 一份 Anthropic CSV（3 天 2 模型） When 导入 Then 表格 6 行 + 合计，数值与 CSV 一致
  - [x] Given 未知表头的 CSV Then 提示不支持，不保存

### FR-7 项目别名
- 描述：统计页按项目表、会话页的项目名可改为别名。
- 规则：项目名本来就是工作目录的文件夹名（`source.Project`），别名按文件夹名记，不分工具；行内「改名」，存 `settings.ProjectAliases`；留空恢复原名；悬停显示原名。只改显示，统计仍按文件夹分行。CLI `stats … project` 同样显示别名。导出按 日×工具×模型，没有项目列，不涉及。
- 验收：
  - [x] Given 把 `code-speed-wt-3` 改名为 `code-speed（worktree）` Then 统计和会话页都显示新名，悬停显示原名

### FR-8 CodeBuddy 数据源
- 描述：读取 CodeBuddy Code CLI 自己的数据目录 `~/.codebuddy/projects`。
- 规则：与 WorkBuddy 同格式，作为 workbuddy 包里的第三个源 `codebuddy`，有独立名称和颜色（`#7c3aed`）；CLI 自己的 `CODEBUDDY_CONFIG_DIR` 覆盖目录（只影响 CodeBuddy，不影响 WorkBuddy）。
- 验收：
  - [x] Given `~/.codebuddy/projects` 下有会话 JSONL Then 面板出现 CodeBuddy，速度与用量正常

## 6. 数据与接口
- `usage.Response`：新增 `RecordedUSD float64 \`json:"recordedUsd,omitempty"\``。
- `engine.Agent`（快照里的活跃会话）：新增 `CacheExpiresMs int64`（0 表示无缓存），由引擎从近期回复算出，解析器不变。
- 历史聚合 `Agg`：新增 `RecordedUSD`、`RecordedN`。`history.json` 新字段缺省为 0，无需迁移。
- `pricing.Custom.Multipliers`：值类型 `pricing.Multiplier`，可写数字或 `[{value, from, to}]`（日期按本地零点，`to` 不含；无日期的一条作为兜底），旧写法不变。
- `settings.Settings`：新增 `CostMode string`（`calculate`|`recorded`|`recordedOnly`，空=calculate）、`ProjectAliases map[string]string`、`Alerts.Expiring bool`、`Alerts.ExpiringPercent float64`。
- 接口：`GET /api/quota-history` 增加 `windows[]`（`startMs,endMs,peakPercent,tokens,costUSD,approx,reached`，以及 gap 行）；`POST /api/bills`（上传）、`GET /api/bills/:id/reconcile`、`DELETE /api/bills/:id`。
- 存储：`<appdir>/bills/<id>.csv` + `bills.json`（来源、起止日期、导入时间）。

## 7. 界面与交互
- 额度历史弹窗：曲线下方加「过去的窗口」表格，沿用 price-review 弹窗的表格样式；无数据时显示“还没有已结束的窗口”。
- 概览活跃会话行：在上下文占用右侧加一个小字段，不另起行。
- 设置 › 价格：加「费用口径」单选、「导入账单」按钮；倍率编辑器每行可加时间段。
- 对账：新 dialog，沿用 `price-review` 结构（标题、说明、表格、底部按钮「换算成倍率」）。
- 设置 › 提醒：加「额度快过期但还剩很多」开关和百分比。
- 按 13 寸窗口（约 1280×720）和 400px 面板宽度检查。

## 8. 边界与异常
- 额度采样中途缺失（app 没开）：窗口峰值按已有采样，行上标“数据不全”。
- 时钟回拨或 `resetsAtMs` 抖动：沿用 `quotaResetJitter` 合并同一窗口。
- CSV 很大（>20MB）拒绝；编码非 UTF-8 提示；金额字段非数字的行跳过并计数。
- 倍率时间段格式错误：保存前校验，沿用 `custom.go` 的报错方式。
- 记录费用为负或 NaN：视为无记录。

## 9. 技术方案要点
- 复用：`quota_history.go` 采样、`history.go` 按小时数据、`reprice.go` 重算、`binding.go`/别名归一、`price-review` 弹窗样式、`alerts.fire` 去重。
- 修改：
  - `internal/engine/quota_history.go`：从采样派生窗口列表和空闲间隔。
  - `internal/usage/response.go`、`state.go`：新字段。
  - `internal/source/pi`、`cline`、`opencode`：读记录费用。
  - `internal/source/claude.go` 及写缓存字段的解析器、`engine`：计算 `CacheExpiresMs`。
  - `internal/engine/history.go`、`period.go`：累加记录费用，按口径出数；项目别名在出口处替换。
  - `internal/pricing/custom.go`、`pricing.go`：时间段倍率。
  - `internal/alerts/alerts.go`、`internal/settings/settings.go`：新提醒和设置。
  - `internal/source/workbuddy/workbuddy.go`：加 `codebuddy`。
  - `internal/gui/handler.go`、`assets/*`、`i18n.js`：接口和界面。
- 新增：`internal/engine/bills.go`（CSV 解析 + 对账，纯函数可测）、`internal/service/bills.go`（存取）。
- 依赖与风险：无新依赖。历史文件加字段向后兼容；倍率 JSON 兼容旧格式，需测试。

## 10. 任务拆分
- [x] T1 CodeBuddy 数据源 + 测试数据（FR-8）
- [x] T2 项目别名：设置、出口替换、界面（FR-7）
- [x] T3 缓存倒计时：AgentState 字段、解析、概览显示（FR-2）
- [x] T4 额度将过期提醒（FR-3）
- [x] T5 过去的窗口：引擎派生 + 弹窗表格（FR-1）
- [x] T6 倍率时间段：解析、校验、编辑器（FR-4）
- [x] T7 记录费用：解析器、聚合、口径切换、明细（FR-5）
- [x] T8 账单导入与对账、换算成倍率（FR-6，依赖 T6）
- [x] T9 README（中英）补上这批功能，以及之前已上线但未写入的额度历史、会话搜索、iCloud 同步等
- [x] T10 对照验收标准自查；13 寸窗口截图

## 11. 假设与待定
- 假设：
  - 用户选“按推荐”：5h 窗口放在额度历史弹窗；口径三选一默认自己算；账单只对账不替换；缓存倒计时只在活跃会话行。
  - 额度将过期提醒的阈值默认 40%、提前 24 小时，默认关闭。
  - 倍率时间段按请求结束时间匹配，本地时区解析日期。
  - CodeBuddy 目录为 `~/.codebuddy/projects`、格式同 WorkBuddy（依据 AgentMeter 文档与 workbuddy 包注释，未用真实数据核实）。
- 待定：
  - 各工具记录费用的确切字段（Pi 的 `usage.cost.total`、Cline 的 `totalCost`、OpenCode 的 `cost`）实现时按测试数据核实。
  - Anthropic / OpenAI 账单 CSV 的表头以实现时下载的真实样本为准。

## 变更记录
- 2026-12-10 创建
- 2026-12-10 开始开发：FR-2 倒计时随活跃会话行消失、只对写缓存的会话显示；FR-7 别名按文件夹名、不涉及导出；FR-8 用 `CODEBUDDY_CONFIG_DIR`；FR-1 需要新存「过去的周期」摘要
- 2026-12-11 界面按样稿完成，T2–T10 完成。与规格不同之处：
  - FR-1：过去的窗口对所有额度窗口都显示（不只 5 小时）；提前重置的窗口在下一期开始处截止并标「提前」，旧数据在显示时同样截止。
  - FR-5：口径存在 `custom-prices.json` 的 `costMode`（和倍率一起保存），由 `pricing.Table.ResponseCost` 统一处理；聚合只多记 `Recorded`（有记录的请求数）。切换口径只影响新数据，已统计的日子用「重新计价」（重读日志）更新，界面有提示——不做“不重读日志直接换算”。记录的费用不乘倍率。Cline 新格式（`messages.json` 的 `metrics.cost`）也读。
  - FR-6：没有真实的 Anthropic / OpenAI 导出样本，按表头找「日期、模型、费用（美元）」三列（`usage_date_utc`、`model`、`cost_usd`、`start_time`（Unix 秒）、`line_item`、`amount_value` 等），有币种列且不是 USD 则拒绝。对账另列「账单里没有」（本机用了同 provider 的模型、账单没列）。「换算成倍率」用两边都有的行算出 账单 ÷ 估算，写成对应 Agent（`sources`）的时间段倍率，乘上已有的不分时段倍率；时间段与已有时间段重叠时保存会被拒绝并提示。接口为 `GET/POST/DELETE /api/bills`。
