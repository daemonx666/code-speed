---
title: 分享与导出（规格 ④ / 4）
status: draft
created: 2026-12-10
project: code-speed
---

# 分享与导出（规格 ④ / 4）

> 一句话需求：从竞品调研里挑出不侵入会话、不含多机与自动化的功能来做；本份是“分享与导出”主题：本地年度回顾图、GitHub Profile SVG 卡片、贡献图导出。

## 1. 现状与定位
- 项目定位：code-speed 是常驻菜单栏/托盘的桌面应用（Go + Wails v3 + WebView），只读各编码 agent 的本地日志；隐私承诺是“数据不离开你的电脑”。
- 为什么做：用户想晒自己用 agent 的情况（年底回顾、GitHub 主页），现在只能截图面板；CSV/JSON 导出适合分析，不适合分享。

相关现有功能：
| 功能 | 位置 | 现在怎么工作 | 与本需求的关系 |
|---|---|---|---|
| 活跃日历 | `internal/engine/activity.go`、统计页 `#activity-card` | 53 周每天的请求、token、费用，当前/最长连续、活跃天数、最高的一天 | 复用：贡献图与回顾里的热力图（FR-1、FR-3） |
| 统计时段 | `engine/period.go` | 日/周/月/年/全部，按工具/模型/项目/强度拆分 | 复用：年度汇总（FR-1） |
| 每日峰值 | `day.peak` | 当天最高实时速度 | 复用：「最快的一天」 |
| 各模型速度 | `dist.go` `speedRows` | 任意时段的中位速度 | 复用：年度最快模型 |
| 导出 | `internal/service/extras.go` `Export`、`/api/export` | CSV/JSON 写到「下载」目录（没有则 code-speed 目录） | 复用：保存位置与文件命名方式 |
| 隐私模式 | 规格 ③ FR-1 | 遮盖金额与项目名 | 关联：分享内容本身就默认不含项目名、金额 |
| 货币 | `settings.Currency` | 显示币种与汇率 | 复用：勾选显示费用时的格式 |

## 2. 对标参考
| 产品 | 做法 | 借鉴 | 不采用 |
|---|---|---|---|
| tokscale `wrapped` | 本地用字体库渲染 PNG 年度回顾 | 本地生成、包含热力图和排名 | 依赖字体渲染库；排行榜提交 |
| tokscale profile widget | GitHub Profile 嵌入 SVG（由服务端生成） | SVG 卡片与 README 嵌入片段 | 服务端托管、定时提交 |
| tokscale graph export | 导出 2D/3D 贡献图 | 2D 贡献图导出 | 3D |
| GitHub 贡献图 | 53 周 × 7 天格子，5 级颜色 | 布局与分级方式 | — |

结论：SVG 在 Go 端生成（纯函数、可测、无字体依赖）；PNG 由面板 WebView 把同一份 SVG 画到 canvas 导出，与界面所见一致。

## 3. 目标与非目标
目标：
- G1 一键得到一张可直接发朋友圈/推特的年度回顾 PNG。
- G2 得到一个可放进 GitHub Profile README 的 SVG 卡片和引用片段。
- G3 活跃日历可单独导出为 PNG/SVG。

非目标（本版不做）：
- 上传、排行榜、公开主页、定时自动更新、写入 git 仓库。
- 多页故事式回顾、3D 贡献图、多套视觉主题。

## 4. 用户与场景
1. 12 月底，统计页点「年度回顾」，弹窗显示今年的卡片；勾不勾「显示费用」，点「保存 PNG」或「复制图片」。
2. 设置 › 数据 › 「GitHub 卡片」，选内容和配色，点「导出 SVG」，复制给出的 Markdown 片段贴进 profile 仓库 README，自己提交。
3. 活跃日历卡片右上角「导出」→ PNG 或 SVG。

## 5. 功能需求

### FR-1 年度回顾卡片
- 描述：统计页新入口「年度回顾」，弹窗内显示 1080×1350 的卡片预览，可导出。
- 规则：
  - 年份默认今年，可切换到有数据的往年；今年未结束时标题写「2026（截至 12 月 10 日）」。
  - 内容：总 token、请求数、活跃天数、最长连续天数、最常用的 3 个工具（按 token，带工具色）、最常用的 3 个模型、最快的模型（中位速度，回复 ≥ 30 条）、最快的一天（`peak`）、最忙的一天（token 最多）、全年热力图、页脚「code-speed」小字。
  - 「显示费用」勾选项，默认不勾；勾选后加「API 价格折算 $X」并注明“按 API 价格估算”。
  - 永不出现项目名、路径、会话标题。
  - 隐私模式开启时，「显示费用」不可勾选。
  - 操作：「保存 PNG」写到下载目录 `code-speed-<年>.png`；「复制图片」复制到剪贴板。
  - 当年数据 < 7 个活跃日时，显示「数据还不够做回顾」并仍允许导出。
- 验收：
  - [x] Given 2026 年有 200 个活跃日 When 打开年度回顾 Then 卡片各项数值与统计页「年」时段一致
  - [x] Given 未勾「显示费用」 Then 导出的 PNG 中没有任何金额
  - [x] Given 点「保存 PNG」 Then 下载目录出现 1080×1350 的 `code-speed-2026.png`

### FR-2 GitHub Profile SVG 卡片
- 描述：设置 › 数据 › 「GitHub 卡片」，生成静态 SVG 文件和 README 引用片段。
- 规则：
  - 尺寸 495×195（与常见 GitHub stats 卡片一致）。
  - 可选内容（最多 4 项）：近 30 天 token、全部 token、当前连续天数、最常用工具、最快模型速度、近 30 天活跃热力条；「费用」默认不选。
  - 配色：浅色、深色、跟随 GitHub（SVG 内用 `prefers-color-scheme` 媒体查询）。
  - 文字只用系统字体栈，不嵌字体；数字用 `Numbers` 设置的格式。
  - 「导出 SVG」写到下载目录 `code-speed-card.svg`，同时显示可复制的片段：`![code-speed](./code-speed-card.svg)`，并提示“更新卡片需要重新导出并提交”。
  - 卡片右下角写生成日期，避免被误认为实时数据。
- 验收：
  - [x] Given 选「全部 token」「当前连续」「最快模型」 When 导出 Then SVG 合法（可被浏览器与 GitHub 渲染），包含这 3 项与生成日期
  - [ ] Given 配色为「跟随 GitHub」 Then 在 GitHub 浅色/深色主题下文字都可读

### FR-3 贡献图导出
- 描述：统计页活跃日历卡片加「导出」菜单：PNG、SVG。
- 规则：
  - 内容：53 周格子（5 级颜色，分级与面板一致）、月份和星期标签、右下角图例、顶部一行「当前连续 / 最长连续 / 活跃天数」。
  - 指标可选：token（默认）或请求数；不提供费用。
  - 跟随面板当前主题配色；PNG 按 2 倍像素导出。
  - 文件名 `code-speed-activity-<日期>.png|svg`，写到下载目录。
- 验收：
  - [x] Given 点「导出 › SVG」 Then 下载目录出现 SVG，格子颜色与面板一致
  - [x] Given 深色主题下导出 PNG Then 为深色背景

## 6. 数据与接口
- 引擎：新增 `Engine.Year(year int) YearSummary`（总量、Top 工具/模型、最快模型、最快日、最忙日、活跃度），基于现有 `days` 与 `dist`，不新增存储。
- 渲染（Go，纯函数）：`share.YearSVG(YearSummary, Options) []byte`、`share.CardSVG(CardData, Options) []byte`、`share.ActivitySVG(Activity, Options) []byte`。
- 接口：
  - `GET /api/share/year?year=2026&cost=0` → SVG
  - `GET /api/share/card?items=...&theme=auto` → SVG
  - `GET /api/share/activity?metric=tokens&theme=dark` → SVG
  - `POST /api/share/save`（`{name, kind: "png"|"svg", data}`）→ 写到下载目录，返回路径；文件名只允许固定前缀 + 日期/年份。
- PNG：前端把 SVG 画到 `canvas`（年度回顾 1080×1350、贡献图 2×）后 `toBlob`，交给 `/api/share/save`；复制图片用 `navigator.clipboard.write`（不支持时隐藏按钮）。
- 设置：`settings.Card{Items []string, Theme string, Cost bool}` 记住上次的 GitHub 卡片选择。

## 7. 界面与交互
- 年度回顾：沿用 `price-review` 类 dialog；左侧（或上方，13 寸下）缩放显示卡片预览，下方为年份下拉、「显示费用」、「保存 PNG」「复制图片」。
- GitHub 卡片：设置 › 数据 下的小节，勾选项 + 配色 + 预览 + 「导出 SVG」+ 片段复制框。
- 活跃日历：卡片标题右侧加一个「导出」小按钮（下拉 PNG/SVG），与 `status-refresh` 等小按钮样式一致。
- 保存成功后显示 toast「已保存到 下载/xxx.png」，可点击在 Finder/资源管理器中显示。

## 8. 边界与异常
- 没有「下载」目录：沿用 `Export` 的回退（code-speed 目录）。
- 同名文件已存在：追加 `-2`、`-3`，不覆盖。
- 工具名或模型名过长：SVG 内截断加 `…`。
- 年份内没有任何数据：年份下拉里不出现。
- SVG 中所有文本需 XML 转义（模型名可能含 `<`、`&`）。
- WebView 不支持 `clipboard.write` 图片（部分 Linux WebKitGTK）：隐藏「复制图片」。

## 9. 技术方案要点
- 复用：`engine.Activity`、`Period`、`speedRows`、`day.peak`；`service/extras.go` 的下载目录与回退；面板主题变量；`Currency.Format`、数字格式。
- 修改：
  - `internal/engine`：`year.go`（`YearSummary`）。
  - `internal/gui/handler.go`：`/api/share/*`。
  - `internal/service/extras.go`：抽出通用的「保存到下载目录、不覆盖」函数。
  - `internal/settings/settings.go`：`Card`。
  - `internal/gui/assets/*`、`i18n.js`：年度回顾弹窗、GitHub 卡片设置、日历导出按钮。
- 新增：`internal/share/`（三个 SVG 渲染器，`encoding/xml` 转义，快照测试）。
- 依赖与风险：无新依赖。SVG 在三平台 WebView 中画到 canvas 的字体可能不同，导出 PNG 前需截图核对。

## 10. 任务拆分
- [x] T1 `YearSummary` 与测试（FR-1 数据）
- [x] T2 `internal/share` 三个 SVG 渲染器与快照测试
- [x] T3 保存到下载目录（不覆盖）与 `/api/share/*`
- [x] T4 HTML 样稿：年度回顾卡片、GitHub 卡片、贡献图（开发界面前给用户确认）
- [x] T5 年度回顾弹窗、PNG 导出、复制图片（FR-1）
- [x] T6 GitHub 卡片设置与导出（FR-2）
- [x] T7 活跃日历导出（FR-3）
- [ ] T8 对照验收标准自查；三平台 PNG 核对；13 寸窗口截图

## 11. 假设与待定
- 假设：
  - 用户选“按推荐”：单张卡片 + PNG；SVG 只生成文件由用户自己提交；金额默认不显示、可勾选。
  - 年度回顾卡片 1080×1350（适合社交平台竖图）；GitHub 卡片 495×195。
  - 最快模型门槛 30 条回复。
- 待定：
  - 卡片视觉风格在样稿阶段定。

## 变更记录
- 2026-12-10 创建
- 2026-12-11 后端与界面按样稿完成（T1–T7）。说明：
  - SVG 在 Go 里生成（`internal/share`），PNG 由面板用 canvas 转出；年度回顾 1080×1350，活跃日历按 2 倍导出。
  - 年度回顾接口用响应头 `X-Active-Days` 告诉面板活跃天数，不足 7 天时提示。
  - 「跟随 GitHub」配色用 `prefers-color-scheme` 媒体查询；还没在 GitHub 上实际看过（FR-2 第二条验收未勾）。三平台 PNG 核对（T8）未做。
