# AGENT_LOG

AI/代理每轮修改的项目记录。最新一条在最上方，只追加、不覆盖历史；格式与规则见 `AGENTS.md` 末节。

<!-- 新记录插入到本行下方 -->

## 2026-12-16 17:16 — 补齐 MIT 许可证、CI/发布工作流与开源社区健康文件
- 执行者：Freecode 编码代理
- 目标：为开源项目申请审核补齐许可证、可运行的 CI、首个版本发布流程与社区协作文件。
- 改动：
  - 新增 `LICENSE`：MIT License，Copyright (c) 2026 SunIBAS。
  - 修改 `.github/workflows/ci.yml`：触发分支改为 `master` 与 `main`，新增 `workflow_dispatch`，修复 gofmt 提示乱码并新增独立二进制构建步骤。
  - 新增 `.github/workflows/release.yml`：推送 `v*` 标签时跨平台构建（Linux/macOS/Windows，amd64/arm64）并生成 SHA256SUMS 与 GitHub Release。
  - 新增 `.github/dependabot.yml`、`.github/ISSUE_TEMPLATE/bug_report.yml`、`.github/ISSUE_TEMPLATE/feature_request.yml`、`.github/ISSUE_TEMPLATE/config.yml`、`.github/pull_request_template.md`。
  - 新增 `CONTRIBUTING.md`、`CODE_OF_CONDUCT.md`、`SECURITY.md`、`CHANGELOG.md`（0.1.0）。
  - 修改 `README.md`、`README.en.md`：增加 License 与 CI 徽章、文档索引条目及许可证说明段落。
- 验证：
  - `gofmt -l .` 无输出；`go vet ./...` 通过；`go test ./...` 全部通过；`go build ./...` 通过。
  - 已提交并推送 `d6a2829`（许可证、社区文件、README）；`220ac99`（CI 与发布工作流）及标签 `v0.1.0` 因远端凭据缺少 `workflow` scope 暂未推送。
- 遗留：
  - 需更新 GitHub PAT 的 `workflow` scope（或改用其他授权方式）后执行 `git push origin master && git push origin v0.1.0`，再确认 CI 与 Release 工作流运行成功。

## 2026-12-16 17:03 — 管理前端全面国际化（中文 / English）
- 执行者：Freecode 编码代理
- 目标：将 `web/` 管理界面所有用户可见文案、提示、占位符、标题、aria-label、确认框、空状态、校验提示与帮助内容改为支持中英双语，并可一键切换、记住选择。
- 改动：
  - 新增 `web/js/i18n.js`：轻量国际化模块，中文源文案作为 key，支持 `{name}` 参数插值、`localStorage` 持久化语言选择（`mockserver.lang.v1`）、`t/getLang/setLang/toggleLang/applyLang/locale`。
  - 新增 `web/js/i18n.en.js`：英文词典（约 1580 条 key）。
  - 修改 `web/index.html`、`web/style.css`、`web/js/main.js`：顶部栏新增 `EN / 中文` 切换按钮与样式；按路由更新 `document.title`；注册全局 `$t`、`$name`、`$summary`；`<html lang>` 随语言更新。
  - 修改 `web/js/api.js`、`web/js/ui.js`、`web/js/store.js`、`web/js/utils.js`：错误提示、复制提示、确认框默认文案、状态/模式/缓存文案、日期与数字格式化接入 i18n；新增内置样例名称展示翻译 `displayName` 与校验摘要/变量说明本地化 `localizeSummary`/`localizeServerMessage`。
  - 修改全部视图 `web/js/views/Overview.js`、`Console.js`、`RulesView.js`、`RuleEditor.js`、`DatasetsView.js`、`RelationsView.js`、`PromptsView.js`、`CacheView.js`、`LogsView.js`、`SettingsView.js`、`HelpView.js`：模板与 JS 逻辑中的全部界面文案、toast、确认框、空状态、表头、按钮、tab、drawer、modal、placeholder、title、aria-label、校验信息与帮助页 FAQ 均接入 `$t`/`t`；动态常量（模式、操作、模板字段、路由模板、内置样例元数据）在渲染时翻译；内置分组/规则/库名在只读展示处按当前语言显示。
  - 修改 `README.md`、`README.en.md`：补充管理界面中英文切换说明。
- 验证：
  - 全部 `web/js`（除第三方 `vue.global.prod.js`）执行 `node --check` 通过；`node --check web/js/i18n.en.js` 通过。
  - 词典静态校验：dict 1582 / used 1409 / dup 0 / missing 0；动态常量校验 help 97 项 missing 0；全部渲染常量缺失项为数据示例本身。
  - `gofmt -l .` 无输出；`go vet ./...` 通过；`go test ./...` 全部包通过；`go build ./...` 通过；`go build -o bin\mock_server.exe .` 通过。
  - 使用隔离临时实例（`127.0.0.1:18089` 与临时 `system.db`）和无头 Chrome 逐页扫描 `#/overview`、`#/prompts`、`#/console`、`#/rules`、`#/rules/new`、`#/datasets`、`#/relations`、`#/cache`、`#/logs`、`#/settings`、`#/help`、内置规则编辑器与导出弹窗：中文模式页面正常；切换到英文后仅保留语言按钮文字、帮助页实际内置样例载荷/日志示例等数据文本，控制台无异常、无 `undefined`；语言切换按钮实时生效并持久化。临时实例与无头浏览器已停止并清理。
- 遗留：
  - 后端接口返回的动态校验错误/API 错误正文保持服务端中文（前端已处理固定格式校验摘要、无分组提示与内置名称）；如需全英文错误信息需另做后端多语言。
  - 本次改动未自动 `git commit`。

## 2026-12-16 16:03 — 新增英文版 README.en.md 并添加中英文互跳入口
- 执行者：Freecode 编码代理
- 目标：提供英文版文档 `README.en.md`，并在中文 `README.md` 顶部增加跳转入口。
- 改动：
  - 新增 `README.en.md`：完整英文版项目介绍，包含 4 张英文 Mermaid 图、10 张管理界面截图与全部核心功能说明。
  - 修改 `README.md`：顶部新增 `**简体中文** | [English](README.en.md)` 语言切换入口，并在「文档索引」表格中补充英文版入口。
- 验证：
  - 校验 `README.en.md` 中引用的 10 张 `docs/screenshots/*.png` 图片路径全部存在。
  - 使用 Node 脚本校验 `README.md` 与 `README.en.md` 的 Markdown 内部锚点及本地文件链接全部通过。
- 遗留：无。

## 2026-12-16 15:13 — 整理项目、完善 .gitignore 与重写图文并茂 README.md
- 执行者：Freecode 编码代理
- 目标：整理项目格式与忽略规则，补充新页面截图，重写一份清晰准确且图文并茂的完整 `README.md`。
- 改动：
  - 格式化 7 个未通过 `gofmt` 的 Go 源码文件（`internal/admin/ai.go`、`internal/admin/datasets.go`、`internal/admin/datasets_test.go`、`internal/mcp/mcp.go`、`internal/rule/conditional_test.go`、`internal/store/datasets.go`、`internal/store/models.go`）。
  - 修改 `.gitignore`：补齐 `/data/`、`/logs/`、`/mock_server`、`*.dll`/`*.so`/`*.dylib`、`*.sqlite`/`*.sqlite3`、`*.pack`、`.claude/`、`.cursor/`、`temp/`、`*.orig`/`*.rej`、`*.prof`、`*~` 等忽略规则。
  - 修改 `.gitattributes`：补充 `*.jpeg`、`*.webp`（binary）、`*.json`（LF）、`*.ps1`（CRLF）。
  - 修改 `AGENTS.md`：同步项目概览与 `internal/mockgen/`、`internal/dataset/`、`internal/mcp/` 等最新目录说明。
  - 新增 4 张管理界面截图：`docs/screenshots/prompts.png`、`docs/screenshots/datasets.png`、`docs/screenshots/relations.png`、`docs/screenshots/settings.png`（基于隔离临时实例与 Edge headless 生成）。
  - 修改 `docs/SCREENSHOTS.md`：补全上述 4 个新页面的目录与逐图说明（共 16 张）。
  - 重写 `README.md`：补齐系统架构图、双请求变量映射图、四种运行模式流转图、AI/MCP 协作时序图（Mermaid），嵌入 10 张核心页面预览截图，全面准确覆盖分组入口、双请求模型、四种模式、Mock.js 模板与条件场景、有状态 CRUD 数据集与关联关系、缓存/版本副本/SSE、WebSocket、CORS、内置样例、AI 与 MCP Server、多 SQLite 迁移与备份、命令行参数与 REST API 速查。
- 验证：
  - `gofmt -l .` 无输出；`go vet ./...` 通过；`go test ./...` 全部包通过；`go build ./...` 通过。
  - `git check-ignore -v` 验证 `bin/mock_server.exe`、`data/system.db`、`data/cache.db-wal`、`logs/mock_server.log`、`redirect.pack`、`.freebuff/project-id` 均被正确忽略。
  - 校验 `README.md` 中引用的全部 10 张 `docs/screenshots/*.png` 文件均存在，并通过图像检查确认 4 张新截图渲染清晰完整；临时实例与临时目录已清理。
- 遗留：
  - 本轮未自动执行 `git commit`，待用户确认工作区改动后自行提交。

## 2026-12-16 15:04 — 新增「关联关系」页面并统一数据集解析逻辑
- 执行者：Freecode 编码代理
- 目标：提供独立页面展示规则与数据集的多对一逻辑关联，并让界面/删除保护与运行时解析顺序（同分组同名 → 全局未分组回退）保持一致。
- 改动：
  - 修改 `web/js/utils.js`：新增 `ruleDatasetName`、`resolveRuleDataset`，按运行时顺序解析规则最终绑定的数据集（分组同名遮蔽全局）。
  - 新增 `web/js/views/RelationsView.js`：「关联关系」页——统计数据集/已引用规则/未被引用数据集/缺失引用；按数据集列出引用规则（方法、路径、操作、规则分组、启用状态、非模拟模式提示、全局回退标记）；列出缺失数据集引用并可一键按规则重建；支持搜索、分组筛选、绑定状态筛选。
  - 修改 `web/js/main.js`：注册 `relations` 视图，顶部导航新增「关联」（位于数据集之后，icon `link`）。
  - 修改 `web/js/store.js`：路由白名单加入 `relations`，页面元信息「关联关系 / 规则与数据集」。
  - 修改 `web/js/views/DatasetsView.js`：`boundRules` 改用 `resolveRuleDataset`，与关联页和运行时一致。
  - 修改 `web/style.css`：追加 `relations-*` 样式与响应式规则（1020px、720px）。
  - 修改 `internal/admin/datasets.go`：`boundRulesForDataset` 基于全部数据集按运行时解析结果判断引用，考虑同分组同名对全局数据集的遮蔽。
  - 修改 `internal/admin/datasets_test.go`：新增 `TestGroupDatasetShadowsGlobalDataset`。
  - 修改 `README.md`、`web/js/views/HelpView.js`：补充「关联」页面说明。
- 验证：
  - `node --check` 对 `RelationsView.js`、`DatasetsView.js`、`utils.js`、`main.js`、`store.js`、`HelpView.js` 通过；脚本确认新视图模板字符串无控制字符。
  - `go test ./...` 全部通过（含新增遮蔽测试与原有删除保护测试）。
  - `go build -o bin\mock_server.exe .` 成功并重启本地实例；`GET /admin/js/views/RelationsView.js` 返回 200。
  - Edge headless 截图确认：真实数据下关联页正常显示 3 个数据集、15 条引用规则及统计/筛选栏；临时实例下「缺失数据集引用」区域与重建按钮正常显示。
- 遗留：
  - 重建按钮、筛选与搜索交互未在浏览器中实际点击验证（仅截图与代码检查）。
  - 关系仍为名称+分组逻辑引用，规则校验尚未强制拦截引用不存在的数据集。

## 2026-12-16 14:53 — 数据集与规则关联增强
- 执行者：Freecode 编码代理
- 目标：明确并强化数据集与规则的关联：删除规则保留数据集；删除被引用数据集需显式确认；规则引用的数据集缺失时可按规则重建。
- 改动：
  - 修改 `internal/admin/datasets.go`：`deleteDataset` 先按运行时匹配规则（同分组同名，或全局数据集被任意分组回退引用）查找绑定规则 `boundRulesForDataset`；仍被引用且未带 `?force=1` 时返回 409 与 `bound_rules`；删除成功响应附带 `bound_rules`。
  - 新增 `internal/admin/datasets_test.go`：覆盖「被引用数据集删除 409 + bound_rules」「删规则不删数据集」「force=1 删除」「全局数据集被分组规则引用」。
  - 修改 `web/js/api.js`：`deleteDataset(id, force)` 支持 `?force=1`。
  - 修改 `web/js/views/DatasetsView.js`：删除确认文案列出受影响规则并提示需重建；有绑定时带 `force=1` 并在成功提示中标注需重建；`boundRules` 匹配逻辑与运行时一致（分组数据集仅同分组引用，全局数据集可被任意分组引用）。
  - 修改 `web/js/store.js`：`deleteRule` 确认框补充数据集保留说明（是否仍被其他规则引用）。
  - 修改 `web/js/views/RulesView.js`：加载数据集列表；规则卡片在数据集缺失时显示「数据集缺失」徽章，详情区提供「按规则重建数据集」（调用 `createDataset`，空种子模板）。
  - 修改 `README.md`、`web/js/views/HelpView.js`、`web/ai.md`：同步数据集与规则关联及 `DELETE /admin/api/datasets/{id}?force=1` 说明。
- 验证：
  - `node --check` 对 `DatasetsView.js`、`RulesView.js`、`HelpView.js`、`store.js`、`api.js` 全部通过。
  - `go test ./...` 全部通过（含新增 `TestDeleteDatasetReferencedByRule`、`TestDeleteGlobalDatasetReferencedByGroupRule`）。
  - `go build -o bin\mock_server.exe .` 成功并重启本地实例；Edge headless 截图确认规则页正常渲染。
- 遗留：
  - 「按规则重建」仅创建基础空数据集，字段规则/约定/派生字段等高级配置需再通过 AI 或配置补全；重建按钮与缺失徽章未在浏览器中实际点击验证。
  - 规则校验仍不拦截「引用了不存在数据集」，只在运行时返回 `DATASET_NOT_FOUND`（界面已提示并可重建）。

## 2026-12-16 14:33 — 数据集页面视觉重做
- 执行者：Freecode 编码代理
- 目标：改善数据集页面观感，使其与规则页等现有界面的设计语言一致。
- 改动：
  - 修改 `web/js/views/DatasetsView.js`：重做模板结构，新增顶部统计卡（数据集数/记录总数/绑定规则数）、数据集卡片头（图标、分组/记录数/主键徽章、更新时间、操作按钮）、元信息胶囊、绑定规则列表，以及展开区的「高级配置 / 种子模板 / 当前数据记录」分面板；新增各面板复制按钮（复用 `copyText`）、`recordsText`、`metaChips`、`stats`、`ruleOpText`。
  - 修改 `web/style.css`：新增 `dataset-*` 样式及响应式规则（表格式统计、卡片、胶囊、绑定规则按钮、双栏详情面板、代码区）。
- 验证：
  - `node --check web/js/views/DatasetsView.js` 通过；脚本确认模板字符串无控制字符。
  - `go build -o bin\mock_server.exe .` 成功；重启本地实例后 `GET /admin/js/views/DatasetsView.js` 返回 200 且包含新内容。
  - 用 Edge headless 截图检查数据集页列表布局，统计卡、卡片头、元信息与绑定规则显示正常。
- 遗留：
  - 未在浏览器中实际点击展开面板、复制与重置按钮验证交互效果。

## 2026-12-16 14:20 — 修复数据集页面模板编译报错
- 执行者：Freecode 编码代理
- 目标：修复打开数据集页面时报 `SyntaxError: Invalid or unexpected token` 的问题。
- 改动：
  - 修改 `web/js/views/DatasetsView.js`：模板字符串内的 `.map(recordText).join('\n')` 改为 `.join('\\n')`，避免 JS 模板字面量提前把 `\n` 转成真实换行导致 Vue 表达式语法错误。
- 验证：
  - `node --check web/js/views/DatasetsView.js` 通过；脚本检查模板部分无控制字符，片段为 `.join('\\n')`。
  - `go build -o bin\mock_server.exe .` 成功。
- 遗留：
  - 未在浏览器中实际打开数据集页面验证（需重启服务加载新 exe）。

## 2026-12-16 14:17 — 「AI 提示词」新增自动识别项目并补全接口模板
- 执行者：Freecode 编码代理
- 目标：在 AI 提示词页增加只需填写分组名称的模板，让 AI 根据当前项目整理所需 Mock 接口、检测已有接口，缺失时自动创建并测试。
- 改动：
  - 修改 `web/js/views/PromptsView.js`：新增并默认选中 `auto` 模板（自动识别项目并补全接口），仅含可选「项目范围提示」；生成的提示词要求 AI 扫描当前项目代码整理接口清单，调用 `GET /admin/api/groups`、`GET /admin/api/rules`（及 `datasets`）比对已有规则，复用已存在接口，只对缺失项调用 `POST /admin/api/ai/apply` 补建，实际请求验证后输出接口状态与 curl 汇总，并遵守能力边界。
  - 修改 `web/ai.md`、`README.md`、`web/js/views/HelpView.js`：同步说明默认自动识别模板及使用方法。
- 验证：
  - `node --check web/js/views/PromptsView.js`、`node --check web/js/views/HelpView.js` 通过。
  - `go test ./internal/admin ./internal/proxy ./internal/dataset ./internal/rule ./internal/mockgen` 通过（均为 cached）。
  - `go build -o bin\mock_server.exe .` 成功；重启本地实例后 `GET /admin/` 与 `GET /admin/js/views/PromptsView.js` 返回 200 且包含新模板。
- 遗留：
  - 未在浏览器中手工点击验证新模板的展示与复制效果。
  - 「项目范围/项目路径」未自动从服务端获取，由 AI 在其所在的项目工作区中自行扫描；若 AI 工具未打开项目目录，需用户在项目上下文中使用生成的提示词。

## 2026-12-16 13:59 — 轻量增强第一批（字段校验/约定/派生动作/日期/条件场景）与「AI 提示词」页面
- 执行者：Freecode 编码代理
- 目标：按已批准的第一批范围补齐 AI 友好的轻量模拟能力（声明式字段校验、可配置约定、派生/固定动作与 patch_all、轻量日期、条件场景），同步文档/能力边界，并新增浏览器「AI 提示词」场景模板页。
- 改动：
  - 修改 `internal/store/models.go`：新增 `DatasetFieldRule`、`DatasetConventions`、`DerivedCondition`/`DerivedAction`/`DatasetDerivedRule`、`MockDatasetOp.Preset`、`MockScenario` 条件字段与 `ConditionalScenario`/`ScenarioCondition`、`MatchScenarioCondition`、`ResolveScenarioFor`，以及规则 `MockResponse.ConditionalScenarios`。
  - 修改 `internal/store/datasets.go`：数据集新增 `config` 列（含旧库 `ALTER TABLE` 迁移）并持久化字段规则/组合唯一/PATCH 白名单/约定/派生字段；新增 `PutDatasetRecordFront`。
  - 修改 `internal/dataset/dataset.go`：实现字段校验与 `fields` 错误、组合唯一约束、PATCH 白名单、`conventions`（分页吸附/页码夹取/DELETE 状态码/小写错误码/冲突状态码/主键前缀起始与字符串 ID/创建默认值/插到最前/每日种子）、`derived_fields`、`preset` 合并、`patch_all`。
  - 修改 `internal/mockgen/mockgen.go`：新增 `@date_ago(n[, iso|datetime])` 与 `@date_range` 占位符并加入内置占位符清单。
  - 修改 `internal/rule/validate2.go`：校验 `conditional_scenarios`（场景引用与条件字段）并允许 `patch_all` 操作。
  - 修改 `internal/rule/upstream.go`：`BuildSpecKey` 将 mock 条件场景解析结果纳入缓存 Key，避免不同条件场景串缓存。
  - 修改 `internal/proxy/proxy.go`：mock 模式使用 `ResolveScenarioFor(Query, Headers)` 解析条件场景；模板渲染按要求传递变量。
  - 修改 `internal/admin/datasets.go`、`internal/admin/ai.go`：创建数据集接口接收新配置字段；`/admin/api/ai/schema` 增加 `dataset_syntax`、`conditional_scenarios`、`capability_boundaries` 与扩展 `apply_example`；`ai/apply` 持久化数据集配置并映射规则 `conditional_scenarios`。
  - 新增测试：`internal/dataset/dataset_advanced_test.go`、`internal/mockgen/date_test.go`、`internal/rule/conditional_test.go`、`internal/proxy/conditional_test.go`、`internal/admin/ai_advanced_test.go`。
  - 新增 `web/js/views/PromptsView.js`：提供 CRUD、仪表盘统计、登录/鉴权、分页筛选、状态派生动作、批量已读 6 个场景模板与可编辑参数表单，生成完整提示词；分组名称必填并校验 slug，分组已存在时显示非阻塞警告；输出文本框可手动选择，复制失败时自动全选提示 Ctrl+C。
  - 修改 `web/js/main.js`、`web/js/store.js`：注册 `/prompts` 视图与顶部导航「AI 提示词」，补齐 `parseHash` 白名单（含 `datasets`/`prompts`）与 `pageMeta`。
  - 修改 `web/style.css`：新增提示词页布局、输出框与响应式样式。
  - 修改 `web/js/views/DatasetsView.js`：展示字段规则、组合唯一、PATCH 白名单与高级配置 JSON（field_rules/unique_constraints/patch_fields/conventions/derived_fields）。
  - 修改 `web/js/views/RuleEditor.js`：编辑器保留与编辑数据集 `preset`、新增 `patch_all` 选项，并支持以 JSON 编辑/保存 `conditional_scenarios`。
  - 修改 `web/js/views/HelpView.js`、`web/ai.md`、`README.md`：同步新能力（3.7–3.10 节）、能力边界与替代做法、AI 提示词页与管理接口说明。
- 验证：
  - `node --check` 校验 `PromptsView.js`、`RuleEditor.js`、`DatasetsView.js`、`HelpView.js`、`store.js`、`main.js` 全部通过。
  - `go test ./...` 全部通过（包含新增 dataset/mockgen/rule/proxy/admin 测试）。
  - `go build -o bin\mock_server.exe .` 成功；重启本地实例后 `GET /admin/`、`GET /admin/api/ai/schema`、`GET /admin/ai.md`（含 3.10 能力边界）、`GET /admin/js/views/PromptsView.js` 均返回 200。
- 遗留：
  - 未在浏览器中进行手工视觉与点击验收（提示词表单生成/复制/分组存在警告、规则编辑器新增字段、数据集高级配置展示）。
  - 现有数据库的 `datasets.config` 迁移仅由代码与单测覆盖，尚未对用户旧库手工核验（重启已成功打开当前库）。
  - 跨数据集聚合占位符（`${ds:...}`）与可配置请求日志保留行数仍为后续可选项，未实现。

## 2026-12-16 16:35 — 前端新增「数据集」页面并在规则卡片展示 AI 绑定的数据集配置
- 执行者：Freecode 编码代理
- 目标：让用户在管理界面直接看到 AI 通过 `ai/apply` 创建的数据集配置、种子模板、记录与绑定规则，并支持重置/删除。
- 改动：
  - 新增 `web/js/views/DatasetsView.js`：展示所有有状态数据集（名称、分组、记录数、主键、唯一/必填/搜索字段）、绑定的规则列表、`seed_template` 与当前记录预览，支持一键重置与删除。
  - 修改 `web/js/api.js`：新增 `datasets` / `datasetDetail` / `createDataset` / `deleteDataset` / `resetDataset`。
  - 修改 `web/js/main.js`、`web/js/store.js`：新增 `/datasets` 路由与顶部导航「数据集」。
  - 修改 `web/js/views/RulesView.js`：`mode=mock` 规则卡片展示 `mock_response.dataset` 绑定详情（数据集名、操作类型、响应信封、主键参数、默认每页、可过滤字段）与命名场景概要，并提供「查看数据集配置与数据」跳转。
- 验证：
  - `node --check` 校验 5 个 JS 文件通过；
  - `go test ./...` 通过；
  - `go build -o bin\mock_server.exe .` 成功。
- 遗留：未在浏览器中做手工视觉验收，需重启服务后查看。

## 2026-12-16 16:10 — 管理界面支持编辑并保留 mock_response.dataset，完善 AI/MCP 数据集说明
- 执行者：Freecode 编码代理
- 目标：修复规则编辑器保存 `mock_response.dataset` 绑定会被丢失的问题，并在界面与 AI 文档中说明有状态数据集的数据来源和修改方式。
- 改动：
  - 修改 `web/js/views/RuleEditor.js`：模型增加 `mock_response.dataset`；模拟响应面板新增「数据来源 → 绑定有状态数据集」编辑区（名称、操作、主键参数、响应信封、默认页大小、过滤白名单），保存时保留 `dataset`；绑定数据集时隐藏静态模板并让预览提示直接请求入口地址。
  - 修改 `internal/admin/ai.go`、`internal/mcp/mcp.go`：在 `dataset_syntax.how_it_works` 与 `mock_apply` 工具描述中明确「必须用 datasets+auto_crud 或 mock_response.dataset 绑定，静态 template 不会产生有状态数据，以及数据修改/重置方式」。
  - 修改 `web/ai.md`：补充数据集绑定与修改说明。
- 验证：
  - `node --check web/js/views/RuleEditor.js` 通过；
  - `go test ./...` 全部通过；
  - `go build -o bin\mock_server.exe .` 编译成功。
- 遗留：
  - 尚未在浏览器中手工验证规则编辑器的数据集绑定表单；需重启服务加载新嵌入前端后确认。
  - 数据集记录管理与重置目前仍通过管理 API 完成，管理界面暂无独立数据集页面。

## 2026-12-16 15:25 — 修复 /admin/mcp 与 GET /admin/ 路由冲突 panic
- 执行者：Freecode 编码代理
- 目标：修复启动时 `http.ServeMux` 注册 `/admin/mcp` 与 `GET /admin/` 冲突导致的 panic。
- 改动：
  - 修改 `internal/admin/admin.go`：`MountMCP` 改为显式注册 `GET /admin/mcp` 与 `POST /admin/mcp`。
  - 修改 `internal/mcp/mcp_test.go`：在单测中调用 `ad.MountMCP(srv)` 并通过 `ad.ServeHTTP` 分发请求，覆盖 ServeMux 路由冲突回归。
- 验证：
  - `go test ./...` 全部通过；
  - `go build -o bin\mock_server.exe .` 编译成功；
  - 临时实例启动冒烟测试（`127.0.0.1:18099`）正常启动，`GET /admin/mcp` 返回 200 及 8 个工具元信息。
- 遗留：无。

## 2026-12-16 15:20 — 修复 P1 缺陷并实现第二阶段（P2）：有状态 CRUD 数据集与 MCP Server
- 执行者：Freecode 编码代理
- 目标：修复第一阶段测试报告指出的 5 项明确缺陷，并实现第二阶段的有状态 CRUD 数据集引擎与 MCP 协议服务端。
- 改动：
  - P1 缺陷修复：
    - 修改 `internal/store/models.go`、`internal/store/store.go`：`Stats` 新增 `mock` 计数，`hit_rate` 分母纳入 `MOCK`；
    - 修改 `internal/rule/upstream.go`：`mode=mock` 请求带非空 Body 时自动将 Body 哈希纳入缓存 Key；
    - 修改 `internal/proxy/proxy.go`：模板渲染优先使用 `bindings.Values` 原始值，避免 `Authorization` 等敏感头在模拟响应中被脱敏成 `***`；
    - 修改 `internal/mockgen/mockgen.go`：新增 `@iso`、`@iso_now`（ISO 8601 RFC3339）占位符，并支持 `list|${pageSize|10}` 动态数组长度；
    - 修改 `web/ai.md`：在 `X-Cache` 枚举中补全 `MOCK`。
  - 模块 4（有状态 CRUD 数据集）：
    - 修改 `internal/store/models.go`、新增 `internal/store/datasets.go`、修改 `internal/store/store.go`：新增 `datasets` 与 `dataset_records` SQLite 表及持久化 CRUD，`MockResponse` 新增 `Dataset *MockDatasetOp`；
    - 新增 `internal/dataset/dataset.go`、`internal/dataset/dataset_test.go`：实现数据集初始化/重置、分页（`page`/`pageSize`）、精确过滤、关键字搜索（`search`/`q`/`keyword`）、排序（`-field`/`field:desc`/`order`）、增删改查（含 `required_fields` 422、`unique_fields` 409、404 结构化错误信封 `{"error":{"code","message","fields"}}` 与 `data`/`code`/`raw` 三种响应信封）；
    - 修改 `internal/rule/validate2.go`、`internal/proxy/proxy.go`、`internal/proxy/cors.go`：校验 `dataset` 配置、在 `processMock` 接入有状态 CRUD（非异常场景时跳过响应缓存直连 SQLite，异常场景仍优先覆盖）并暴露 `X-Mock-Dataset`/`X-Total-Count`；
    - 新增 `internal/admin/datasets.go`、修改 `internal/admin/ai.go`、`internal/admin/admin.go`、`internal/admin/ai_test.go`：新增 `/admin/api/datasets*` 接口，扩展 `POST /admin/api/ai/apply` 支持声明式 `datasets` 与 `auto_crud` 自动生成 5 条 CRUD 接口。
  - 模块 5（MCP Server）：
    - 新增 `internal/mcp/mcp.go`、`internal/mcp/mcp_test.go`：实现零外部依赖 JSON-RPC 2.0 MCP Server（8 个工具：`mock_get_schema`、`mock_apply`、`mock_preview`、`mock_list_rules`、`mock_switch_scenario`、`mock_dataset_inspect`、`mock_dataset_reset`、`mock_recent_logs`），同时支持 Streamable HTTP（`/admin/mcp`）与 stdio（`-mcp`）；
    - 修改 `internal/admin/admin.go`、`internal/admin/auth.go`、`main.go`：挂载 `/admin/mcp`（受 `-admin-token` 鉴权保护）并新增 `-mcp` 启动参数。
  - 前端与文档同步：
    - 修改 `web/js/views/RulesView.js`、`web/js/views/HelpView.js`、`web/ai.md`、`README.md`。
- 验证：
  - `go test ./...` 全部通过（含新增 `internal/dataset`、`TestAIEndpoints_StatefulDatasetAutoCRUD`、`TestMCP_HTTPAndStdio`）；
  - `node --check web/js/views/RulesView.js`、`node --check web/js/views/HelpView.js` 通过；
  - `go build -o bin\mock_server.exe .` 编译成功。
- 遗留：
  - 前端规则卡片的数据集标签与帮助页说明尚未在浏览器做手工视觉检查。
  - 跨表业务勾稽（如订单明细汇总、KPI 反推、登录态 token 吊销）属于真实后端业务边界，不在 Mock Server 范围内。

## 2026-12-16 14:30 — 实现第一阶段（P1）：纯模拟模式 mode=mock、Mock.js 风格模板引擎与 AI 声明式接口
- 执行者：Freecode 编码代理
- 目标：实现面向 AI（兼顾人工）的无上游纯模拟模式、Mock.js 风格数据生成引擎、单接口落盘开关与批量声明式接口。
- 改动：
  - 新增 `internal/mockgen/mockgen.go`、`internal/mockgen/mockgen_test.go`：纯 Go 轻量模板生成引擎，支持 Mock.js 核心键规则（`list|10`、`list|5-15`、`role|1`、`id|+1`、`age|18-60`、`price|10-99.2`、`active|1`、`stars|3`）、请求变量插值（`${id}`、`${q|default}`、`${int:page|1}` 等）及 30+ 常用占位符（`@cname/@email/@phone/@uuid/@datetime/@image` 等）。
  - 修改 `internal/store/models.go`、`internal/store/store.go`：新增 `ModeMock = "mock"`、`MockScenario`、`MockResponse` 与 `rules.mock_response` 列（含老库自动迁移）。
  - 修改 `internal/rule/spec.go`、`internal/rule/match2.go`、`internal/rule/upstream.go`、`internal/rule/validate2.go`：允许 `mode=mock` 省略 `upstream`，新增 `mock_response` 校验与模板预检，`BuildSpecKey` 支持无上游场景并按 `active_scenario` 隔离缓存。
  - 修改 `internal/proxy/proxy.go`、`internal/proxy/cors.go`、新增 `internal/proxy/mock_mode_test.go`：实现 `processMock`（模板生成、模拟延迟、`cache_enabled` 控制落盘与否、多场景切换与 `X-Mock-Scenario` 响应头）。
  - 新增 `internal/admin/ai.go`、`internal/admin/ai_test.go`、修改 `internal/admin/admin.go`：新增 `GET /admin/api/ai/schema`、`POST /admin/api/ai/preview`、`POST /admin/api/ai/apply`（幂等批量建分组与规则、整批校验、自动试渲染、`dry_run`/`prune` 支持）。
  - 修改 `web/js/utils.js`、`web/js/api.js`、`web/js/store.js`、`web/js/views/RulesView.js`、`web/js/views/RuleEditor.js`、`web/js/views/HelpView.js`：前端支持 `mock` 模式、规则卡片一键切换场景、编辑器模拟响应面板与实时预览。
  - 修改 `web/ai.md`、`README.md`：同步更新纯模拟模式、模板语法与 AI 接口说明。
- 验证：
  - `go test ./...` 全部通过（含新增 `internal/mockgen`、`TestMockMode_DynamicPersistAndScenarios`、`TestAIEndpoints_SchemaPreviewAndApply`）；
  - `go build -o bin\mock_server.exe .` 编译成功；
  - `node --check` 校验 6 个修改后的前端 JS 文件全部无语法错误。
- 遗留：
  - 前端管理界面的 `mock` 模式表单和场景切换下拉框尚未在真实浏览器做手工视觉验收（已通过 JS 语法校验并编入 `bin\mock_server.exe`）。
  - 第二阶段（P2：有状态 CRUD 数据集 + MCP Server）待后续按需实现。

## 2026-12-14 16:04 — 调试台历史列表默认铺满可视高度
- 执行者：DeepSeek 4.1 Flash 10-17（Freecode 编码代理）
- 目标：历史记录列表框默认高度铺满界面（去掉 640px 上限），收起时仍缩回标题条，空状态居中。
- 改动：
  - 修改 `web/style.css`：`.history-panel` 去掉 `align-self: start` 与 `max-height: min(640px,100%)`，改为 `height/max-height: 100%` 随 `.console-layout` 撑满可视区；新增 `.history-panel.collapsed { align-self: start; height: auto; max-height: none; }`（网格 `stretch` 会把 `height:auto` 拉满，必须同时取消拉伸）；`.history-empty` 改为 `flex: 1 1 auto` + 垂直居中；`max-width:900px` 回退块补 `height: auto`；`max-height:800px` 回退块把面板改为 `height: calc(100vh - 120px); min-height: 240px`，矮窗口下仍尽量铺满。
  - 修改 `web/js/views/Console.js`：`<aside class="history-panel card">` 增加 `:class="{ collapsed: !historyOpen }"`。
- 验证：
  - `node --check web/js/views/Console.js` 通过；`go build -o bin\mock_server.exe .` 成功；以 `-db data\mock_server.db` 重启，`/admin/api/stats` 返回 200。
  - CDP 实测：1440×960（视口 1422×864）注入 12 条历史 → `.history-panel` 高 754 = `.console-view` 高 754，列表面板内部滚动 838/675，页面无外层滚动条；1280×900 空历史 → 面板 694 全高、空提示居中；1600×1000 空历史 → 面板 794 全高；1280×760（视口高 664，触发 `max-height:800px`）→ 面板 544（`calc(100vh - 120px)` 生效，原为 340）；点击折叠按钮后面板高 80（`class="history-panel card collapsed"`），恢复展开后回到满高。
- 遗留：
  - 折叠按钮的点击验证通过 CDP 执行 DOM click 完成，未在真实浏览器手工点击。
  - 历史条目较多时最后一条会被列表底部裁切（内部滚动的正常表现），未加渐隐遮罩。

## 2026-12-14 15:37 — 管理界面重排：概览合并首屏、列表页固定头部、调试台收紧；响应式只针对桌面窗口
- 执行者：DeepSeek 4.1 Flash 10-17（Freecode 编码代理）
- 目标：概览页把四项指标合进首屏卡片、下方三卡改为自适应三列并占满宽度；规则/缓存/日志页头部固定、只有列表滚动；调试台历史面板限高可折叠、大屏 ≥400px；并去掉页面多余的整页滚动条。
- 改动：
  - 修改 `web/style.css`：`.app-shell` 改为定高 flex 列（`100vh/100dvh` + `overflow:hidden`），`.app-main` 成为唯一滚动容器（`overflow-y:auto`、padding `22px 26px 26px`，删除 `max-width:1480px` 与 72px 底部内边距）；新增 `.view.scroll-view`/`.scroll-region`（头部固定、列表内部滚动）；`.table-card` 改 flex 列 + 表头 sticky + 分页固定；新增 `.hero-stats/.hero-stat/.hero-foot`、`.overview-columns.three`、`.recent-table` 固定列宽；`.console-layout` 左列 `minmax(400px,440px)`，`.history-panel` 限高 `min(640px,100%)` 并去掉 sticky，`.history-list` 内部滚动；响应式按宽度 1380/1240/1020/900/820/720 分档，另加 `max-height:800px` 在窗口不够高时回退整页滚动。
  - 修改 `web/js/views/Overview.js`：四项统计并入首屏（规则/缓存条目/请求总数 + 监听地址与操作按钮，命中率保留在圆环中），下方改为「最近请求 / 规则概览 / 需要关注」三列，最近请求表改用 `recent-table` 并去掉耗时列。
  - 修改 `web/js/views/Console.js`：历史面板新增折叠按钮（`historyOpen`）与 `.history-body` 包裹；新增 `mainEl`，载入历史后滚回主区顶部。
  - 修改 `web/js/views/RulesView.js`：根节点加 `scroll-view`，提示/错误/加载/列表包进 `.scroll-region`。
  - 修改 `web/js/views/CacheView.js`、`web/js/views/LogsView.js`：根节点加 `scroll-view`。
  - 修改 `web/js/store.js`：新增 `resetScroll()`，`navigate`/`syncRoute` 同时重置 `window` 与 `.app-main` 滚动位置。
- 验证：
  - `go build -o bin\mock_server.exe .` → 成功。
  - 以 `bin\mock_server.exe -db data\mock_server.db` 启动（PID 重开），`GET /admin/api/stats` → 200，规则 19、分组 4、缓存 16，数据与改动前一致。
  - 用 Chrome headless（`--headless=new` + `--remote-debugging-port`）实测布局：1600×1000 规则页 `documentElement.scrollHeight` 904 = `innerHeight`、`.app-main` scrollHeight 842 = clientHeight 842、`.scroll-region` 2434/420（内部滚动）；960×760（视口高 664，触发 `max-height:800px`）`.scroll-region` overflow 为 `visible`，仅 `.app-main` 一条滚动条；1280×900 日志页 `.app-main` 不滚动、`.table-wrap` 1187/361 内部滚动、分页条在视口内；缓存页同理 1140/336；1280×900 调试台注入 24 条历史后 `.history-panel` 440×640、`.history-list` 1682/561 内部滚动、`docScrollH` 804 = `innerHeight`。
  - 截图核对 1600/1280/1024 概览（三列→两列）、960/820 规则页（窄窗口保留文字导航，不退回图标栏）、1280 规则编辑器、1280 帮助页（目录 sticky 正常）、1280 调试台（含历史）。
  - `node --check` 对 `web/js/store.js`、`views/Overview.js`、`views/Console.js`、`views/RulesView.js`、`views/CacheView.js`、`views/LogsView.js` 全部通过。
  - `go test ./...`：根、admin、builtin、proxy、rule、store、wsproto 全部 ok（cached）。
- 遗留：
  - 桌面 Chrome 扩展通道无法连接（无 `DevToolsActivePort`），折叠按钮、真实发送请求等交互未在真实浏览器点击验证，改用 CDP 注入历史 + 尺寸测量替代。
  - 窗口高度低于 800px 时不再固定头部（改为整页滚动），这是有意取舍：固定区在矮窗口下会挤掉列表可视高度。
  - 联调时曾误用不带 `-db` 的参数启动，生成过空的 `data\system.db*`，已移至 `%TEMP%\opencode\db-backup-accidental\`，`data\` 现有文件已核对为 `mock_server.db*` + `cache.db*`。

## 2026-12-14 13:35 — 多 SQLite 可靠性收尾：迁移安全、全库一致性与文档同步
- 执行者：DeepSeek 4.1 Flash 10-17（Freecode 编码代理）
- 目标：按 A–I 审计项直接修复多库/迁移缺陷，补齐自动化测试，统一脚本地址与文档，并完成全量验证。
- 改动：
  - 修改 `internal/store/store.go`：新增 `migrateGate`（RWMutex）与 `beginCacheWrite`/`endCacheWrite`，把缓存写入与迁移/搬移互斥；`PutEntry`、`UpdateEntryContent`、`UpdateEntrySSE`、`CreateVariant`、`UpdateVariant`、`DeleteVariant`、`ReorderVariants`、`DeleteEntry`、`DeleteEntries`、`Flush`、`PurgeExpired` 在迁移期返回 `ErrMigrateBusy`；`Close` 取写锁、`Checkpoint` 取读锁；`DeleteRule`/`DeleteGroup` 在存在引用该分组的未完成迁移时返回 `ErrMigratePending`；`DeleteCacheDB` 改为先拿迁移门锁再检查迁移/绑定，避免关闭连接时仍有在途写入或迁移；`SetDefaultCacheDB` 提交后按库内实际 `is_default` 回填内存，保证并发切换后内存与库一致。
  - 修改 `internal/store/pack.go`：`ImportEntry` 加入迁移门，避免导入把条目写进正在搬离的源库。
  - 修改 `internal/admin/pack.go`：导入规则/缓存时映射 `ErrMigrateBusy`/`ErrMigratePending` 为 409，不再统一 500。
  - 修改 `main.go`：过期清理遇到迁移中（`ErrMigrateBusy`）按预期跳过，不打印失败日志。
  - 修改 `internal/store/migrate.go`：`beginMigration` 改为 `migrateGate.TryLock`，与写入侧互斥且全局单飞；`MigrateRuleCache` 在待恢复迁移覆盖来源/目标分组时拒绝换组。
  - 修改 `internal/admin/admin.go`：新增 `errMigrateBusy`（统一 409）；`entryStoreErr`/`variantStoreErr`/`copyEntry`/`batchDeleteEntries`/`deleteEntry`/`flush` 映射迁移忙；`updateRule` 映射 `ErrMigrateBusy`/`ErrMigratePending`/`ErrDBSameFile`；`deleteRule` 映射 `ErrMigratePending`。
  - 新增 `internal/store/multidb_safety_test.go`：覆盖路径与文件身份判重、同文件迁移拒绝、A→B 中断恢复与改投拒绝、失败保留源与绑定、改绑/换组迁移、`DeleteRule`/`Flush` 全库清理、按实际位置路由与诊断、默认库物化与切换稳定、迁移期写入拒绝、默认库并发、PRAGMA 实测、旧单库拆分不覆盖。
  - 新增 `internal/admin/multidb_api_test.go`：覆盖建库、默认库预览/切换、迁移、恢复状态、删库占用保护、WAL checkpoint 接口。
  - 修改 `main_test.go`：新增 `TestApplySavedRuntimeConfigPriority`（显式参数 > 保存配置 > 默认值）。
  - 修改 `main.go`：帮助文案说明地址优先级与脚本行为。
  - 修改 `scripts/start.bat`、`scripts/start-lan.bat`、`scripts/restart.bat`：`start.bat`/`restart.bat` 不再传 `-addr`，只在旧库存在且 `data\system.db` 不存在时传 `-db data\mock_server.db`；`start-lan.bat` 保留显式 `-addr 0.0.0.0:8080`。
  - 修改 `web/js/api.js`：新增 `setDefaultSQLiteDB(id, confirm)`、`defaultPreview`、`migrationState`、`resumeMigration`、`checkpointWAL`。
  - 修改 `web/js/store.js`：新增迁移状态读取/恢复/WAL 合并 action；默认库切换改为预览+确认；迁移中拦截重复发起并在失败后刷新状态；`refreshAll` 加载迁移状态。
  - 修改 `web/js/views/SettingsView.js`：迁移横幅与恢复按钮、WAL 合并按钮与备份说明、迁移期间禁用设默认/迁到/回默认、地址脚本说明。
  - 修改 `web/js/views/RulesView.js`：待恢复迁移时禁止改绑并提示；区分「迁移已改绑但名称未保存」；迁移期禁用缓存库下拉。
  - 修改 `README.md`、`web/js/views/HelpView.js`：同步地址优先级与脚本行为、默认库只影响新组、迁移四阶段/恢复/写保护、路由一致性、4 条新接口、WAL 与备份建议。
- 验证：
  - `gofmt -w .`（无输出）；`go vet ./...`（无输出）；`go build ./...`（无输出）。
  - `go test ./...`：根 2.459s、admin 5.762s、builtin 0.780s、proxy 6.471s、rule cached、store 5.158s、wsproto cached，全部 ok。
  - `go test -race ./...`：根 4.648s、admin 9.512s、builtin 5.661s、proxy 9.576s、rule 3.699s、store 8.270s、wsproto cached，全部 ok。
  - `node --check` 对 `api.js`、`store.js`、`SettingsView.js`、`RulesView.js`、`HelpView.js` 全部通过。
- 遗留：
  - 桌面浏览器未连接，设置页/分组弹窗未做真实点击验收，仅做接口与静态语法检查。
  - UNC/网络盘与磁盘断开行为无法在本环境复现，仍为 UNKNOWN。
  - 当前 `data/` 仍为旧 `mock_server.db*`，新版首次启动会拆分；启动前建议备份 `data/`。

## 2026-12-14 12:30 — 多 SQLite 收尾：前端设置页、绑库迁移与验证修复
- 执行者：Muse Ember 1.1（Freecode 编码代理）
- 目标：补完基础配置与多 SQLite 的前端（设置页、分组绑库/迁移），修复重建版存储层测试失败，统一 `-db` 默认落点，同步文档。
- 改动：
  - 修改 `internal/store/store.go`：修复 `cacheDBByHash` 未用变量编译错误；`attachVariants` 补 `StorageBytes`（源本+副本）计算；删除 `MigrateGroupCache` 内无用占位调用。
  - 修改 `internal/store/fixes_test.go`：`TestPurgeExpired` 改为通过默认缓存库连接改过期时间（缓存表不在系统库）。
  - 新增 `internal/store/multidb_test.go`：覆盖建第二个缓存库、分组绑库、写入路由、整组迁移与回迁、删库保护、旧单库自动拆分。
  - 新增 `web/js/views/SettingsView.js`：基础配置表单（监听地址、上限、超时、令牌）、SQLite 文件列表（设默认/删登记）、任意磁盘路径新建、分组绑库一览与迁移按钮。
  - 修改 `web/js/api.js`、`web/js/store.js`：新增 config/sqlite-dbs/分组预览与迁移接口封装及 actions；路由识别 `settings`，`pageMeta` 新增设置页标题。
  - 修改 `web/js/main.js`：注册设置视图与导航入口（sliders 图标）。
  - 修改 `web/js/views/RulesView.js`：分组弹窗新增缓存库选择；编辑改绑时先迁移（预览+二次确认）再保存基础字段，新建分组可直接选库。
  - 修改 `web/style.css`：新增设置页与库行样式类。
  - 修改 `main.go`：`-db` 默认值由根目录 `mock_server.db` 改为 `data\system.db`，帮助文案同步。
  - 修改 `README.md`、`web/js/views/HelpView.js`：同步多库落点、设置页与配置/库管理接口说明（帮助新增「配置与多库存储」章节）。
- 验证：
  - `go test ./...` 全部通过；`go vet ./...` 无输出。
  - 临时实例（`%TEMP%\mocktest`，端口 18099，`-db data\system.db`）：`GET /admin/api/stats` 200；建任意路径缓存库成功（`extra\second.db` 自动建目录与表）；分组迁移接口返回成功且分组 `cache_db_id` 正确写入、目标库分组数变为 1；`PUT /admin/api/config` 后配置回读生效（地址 127.0.0.1:19000、上限 48、超时 45，当前监听仍为 18099，符合「地址下次启动生效」）；内置规则 `/redirect/mock/json` 首次 MISS、第二次 HIT，统计 entries=1。
  - 测试实例与临时目录已清理。
- 遗留：
  - `scripts\*.bat` 仍传 `-db data\mock_server.db`，首次启动由 `Open` 自动拆分出 `data\cache.db`，行为兼容但文件名与新默认（`system.db`）不一致；如需统一需改脚本并考虑存量库迁移。
  - 当前 `data/` 仍是旧 `mock_server.db*`，未实际运行新版拆分；下次用新版二进制启动（脚本或手动）时会自动生成 `cache.db` 并平移缓存，启动前建议先备份 `data\`。
  - 多库跨库操作无原子事务（逐库统计/删除、迁移先写目标再删源）；迁移完整性校验未实现；前端设置页未做真实浏览器点击验收（环境无桌面浏览器连接，以接口与静态资源实测代替）。

## 2026-12-14 10:45 — 目录整理：脚本归 scripts/，产物归 bin/data/logs
- 执行者：Muse Ember 1.1（Freecode 编码代理）
- 目标：根目录只保留源码与少量入口文件；构建/启动脚本统一放 `scripts/` 并支持双击构建，运行产物分开存放，`.gitignore` 覆盖新布局。
- 改动：
  - 移动 `start.bat`、`start-lan.bat`、`restart.bat` 到 `scripts/`（git mv 保留历史）；脚本内路径改为 `bin\mock_server.exe` 与 `data\mock_server.db`，并改用 `scripts\stop-mock.ps1` 按完整路径停止本目录的旧进程（替代原来内联 PowerShell 命令，避免 cmd 引号/括号块解析问题）。
  - 新增 `scripts/build.bat`：双击只构建到 `bin\mock_server.exe`，不启动、不动数据库。
  - 新增根目录入口 `build-start.bat`：双击转发到 `scripts\restart.bat`（构建并启动）。
  - 新增 `bin/`、`data/`、`logs/`：`mock_server.exe`、`mock_server.db*`、两个旧 `*.log` 已分别移动过去。
  - 移动 `ai-app.yaml` 到 `docs/ai-app.yaml`，并同步其 build/start/config/logs 路径。
  - 修改 `.gitignore`：新增根级 `/bin/`，保留 `*.exe`、`*.db*`、`*.log` 等覆盖 `data/`、`logs/` 下产物。
  - 修改 `main.go`（-h 提示）、`README.md`（快速开始、构建说明、项目结构）、`AGENTS.md`（运行/构建/产物路径）、`web/js/views/HelpView.js`（局域网脚本名）同步新路径。
- 验证：
  - `go build -o bin\mock_server.exe .` 与 `go test ./...` 通过。
  - 临时实例（`bin\mock_server.exe -addr 127.0.0.1:8097`）：`GET /admin/api/stats` 返回 200，`/admin/` 返回 200。
  - 双击等价路径实测：`cmd /c scripts\build.bat` 成功生成 `bin\mock_server.exe`（EXIT 0）；`cmd /c scripts\restart.bat` 成功构建并启动，`GET http://127.0.0.1:8080/admin/api/stats` 返回既有规则/缓存统计（rules 19 / entries 16），`/admin/` 返回 200；随后已停止测试进程。
  - `git check-ignore` 确认 `bin/` 被忽略；`git status` 中不再出现 `bin/`、`data/`、`logs/` 下的运行产物。
- 遗留：
  - `data\mock_server.db` 已随迁移保留，旧脚本快捷方式（桌面/任务栏如有）需改指向 `scripts\` 或根目录 `build-start.bat`。
  - 本次改动尚未提交 Git（含上一轮缓存批量清理改动）。

## 2026-12-14 09:55 — 缓存占用显示与按 Key 批量清理
- 执行者：Muse Ember 1.1（Freecode 编码代理）
- 目标：缓存页能按规则 / 方法 / 关键词看到匹配结果的响应体占用（B/KB/MB/GB），并支持按 Key 模糊或精确批量删除。
- 改动：
  - 修改 `internal/store/models.go`：`CacheEntry` 新增 `storage_bytes`（源本 + 全部副本的响应体占用）。
  - 修改 `internal/store/store.go`：新增 `EntryFilter`（规则 / 方法 / 关键词 / Key + contains/prefix/suffix/exact）、`CountEntries`、`ListEntriesFiltered`、`DeleteEntries`；列表返回匹配结果的 `bytes`；条目大小、规则 `total_size` 与统计 `total_bytes` 统一含全部副本。`ListEntries` 保留原签名。
  - 修改 `internal/admin/admin.go`：缓存列表支持 `method` 参数并返回 `bytes`；新增 `POST /admin/api/entries/batch-delete`（支持 `dry_run` 预览，空条件返回 400）。
  - 修改 `web/js/api.js`、`web/js/store.js`：缓存列表增加方法筛选与 `bytes`；新增批量删除请求与 action。
  - 修改 `web/js/views/CacheView.js`：新增「当前筛选占用」卡片、方法下拉、按 Key 批量清理弹窗（范围 / 匹配方式 / 实时预览 / 确认）；列表大小含副本并显示悬停说明，详情新增「条目占用」。
  - 修改 `web/style.css`：新增批量清理预览样式。
  - 修改 `README.md`、`web/js/views/HelpView.js`：同步接口、批量清理与占用说明。
  - 新增 `internal/store/batch_test.go`、`internal/admin/batch_test.go`：覆盖 Key 匹配、方法 / 规则筛选、占用统计、预览与级联删除。
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）。
- 验证：
  - `go build ./...`：通过。
  - `go test ./...`：全部通过（store、admin 等）。
  - `node --check`（临时 .mjs）：`CacheView.js`、`store.js`、`api.js` 语法通过。
  - 临时实例（`127.0.0.1:8099` + 临时库）：生成 4 条缓存后 `GET /admin/api/entries` 返回 `bytes:748`；`method=POST` 返回 `bytes:270`；`batch-delete` 预览 `{"bytes":177,"count":1}`；按精确 Key 删除返回 `deleted:1`；`stats.total_bytes` 从 748 降到 492；空条件返回 400。
  - 运行实例 `/admin/js/views/CacheView.js` 与 `api.js` 已包含新代码（确认 embed 生效）。
- 遗留：
  - 浏览器工具未连接桌面端，未能实际点选批量清理弹窗和截图；已通过接口与静态资源检查，建议在本机重启后再点一遍。
  - 本次改动尚未提交 Git。

## 2026-12-12 23:45 — 修正 AI 文档两处错误，实测「修改规则」
- 执行者：Buffy（Freebuff 编码代理）
- 目标：确认「把 ai.md 交给 AI，让它配置 / 查询 / 修改 / 测试接口」这条路径真的可行，并修掉文档里会误导 AI 的地方。
- 改动：
  - 修改 `web/ai.md`：`GET /admin/api/rules` 实际返回规则**数组**，原文写成 `{"rules":[…]}`，已改正；第 1 节新增「能访问到 BASE 才行」，说明 `127.0.0.1` 只有本机 AI 工具能访问，云端网页 AI 需要可访问地址 + `MOCK_ADMIN_TOKEN`，并要求先 `curl BASE/admin/api/stats` 验证连通性。
  - 重新构建 `mock_server.exe`，使运行中服务的 `/admin/ai.md` 带修正。
- 验证：
  - `go build -o mock_server.exe .`：通过。
  - 临时实例（`127.0.0.1:18092` + 临时库）：`GET /admin/ai.md` 返回 200 `text/plain`，两处新文字都能查到。
  - 修改流程黑盒实测（临时实例 `127.0.0.1:18091` + 临时库）：建分组 `ai-mod` → `validate` 返回 `valid:true`、`sample.url=/redirect/ai-mod/x` → 创建 201 → `PUT /admin/api/rules/{id}` 局部更新（改名、关缓存、改 fallback 响应体）返回 200 → `GET /admin/api/rules` 确认 `name=改之后`、`cache_enabled=false`、`body={"v":2}`，同时发现列表接口返回的是数组 → 实调 `/redirect/ai-mod/x` 返回 200、`X-Cache: FALLBACK`、`{"v":2}` → 删除规则 200。
  - 清理：停止临时实例，删除临时库、脚本与临时二进制。
- 遗留：
  - 仍未在真实第三方 AI 工具中跑一遍完整流程（本机无可用密钥），只用脚本按文档跑通。
  - 若用户要让云端 AI 直接连，需要在可访问的地址上启动服务并设置 `MOCK_ADMIN_TOKEN`。
  - 本轮改动（含上一轮 AI 文档）尚未提交 Git。

## 2026-12-12 23:10 — 新增 AI 接入文档与帮助入口
- 执行者：Buffy（Freebuff 编码代理）
- 目标：让 AI 代理能读懂接口、用 JSON 创建规则并在服务里实测规则。
- 改动：
  - 新增 `web/ai.md`：面向 AI 的完整指南，包含最短流程、权限与同源限制、规则 JSON 字段表、5 个可复制示例（固定接口、路径变量、仅匹配变量、拦截+默认响应、WebSocket）、接口清单、测试方法（X-Cache 各取值）、安全边界与常见失败修正。文件随 `go:embed web` 一起发布，运行中可访问 `GET /admin/ai.md`。
  - 修改 `web/js/views/HelpView.js`：帮助页新增「AI 接入」一节（目录项 + 文档地址 + 能做什么 + 权限与安全 + 复制提示词），新增 `openAiDoc` / `copyAiPrompt`，文档地址按当前页面自动计算，支持反向代理子路径。
  - 修改 `README.md`：「文档」表新增 ai.md；新增「AI 接入」小节（入口地址、能力、示例提示词、同源限制）。
  - 修改 `docs/SCREENSHOTS.md`：新增「帮助页 · AI 接入」一图与说明，共 12 张截图。
  - 新增 `docs/screenshots/help-ai.png`。
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）。
- 验证：
  - `node --input-type=module --check web/js/views/HelpView.js`：通过；`go build -o mock_server.exe .`：通过。
  - 临时实例（`127.0.0.1:18090` + 临时库）：`GET /admin/ai.md` 返回 200、`text/plain`，内容为新版本文档。
  - 按文档流程黑盒跑通：建分组 `ai-test` → `POST /admin/api/rules/validate` 返回 `valid:true` 与 `sample.url` → `POST /admin/api/rules` 返回 201 → 调 `/redirect/ai-test/data` 两次得到 `X-Cache: MISS` / `HIT` 且 Key 相同 → `GET /admin/api/logs` 能查到两条记录（hit 1 / miss 1）→ 删除规则与分组均为 200。
  - 无头 Chrome 截图核对帮助页「AI 接入」：目录项、文档地址（带当前端口）、提示词与复制按钮均正常渲染。
  - 清理：停止临时实例与浏览器，删除临时库与脚本。
- 遗留：
  - 本次改动尚未提交 Git（工作区有 5 项改动与 1 张新截图，待用户确认后再提交）。
  - `validate` 返回的 `sample.url` 是相对路径，文档已按相对路径说明；若希望直接给绝对地址，需要改后端行为。
  - 未在真实第三方 AI 工具中跑一遍文档提示词，只按文档用 curl 模拟了完整流程。

## 2026-12-12 22:55 — 仓库整理、截图与 README 补图
- 执行者：Buffy（Freebuff 编码代理）
- 目标：整理项目并准备首次提交 Git；补充管理界面截图，完善 README 与目录说明。
- 改动：
  - 新增 `docs/screenshots/`：11 张截图（overview、console、rules、new-rule、rule-editor、rule-editor-lower、cache、cache-detail、logs、help、mobile-rules），分辨率 1280×900，移动端 390×844，均为全新临时库 + 内置样例 + 少量演示请求。
  - 新增 `docs/SCREENSHOTS.md`：逐图说明、截图环境说明与重新生成截图的命令。
  - 修改 `README.md`：新增「界面预览」图表段与「文档」索引；更新「项目结构」为完整目录树（含 `cmd/`、`web/js/views/`、`docs/screenshots/`、`.github/`、脚本与记录文件）；补充运行产物说明。
  - 修改 `.gitignore`：新增 `*.db-journal`、`.freebuff/`、`_ui_review/`、`tmp/`、`*.bak`、`*.tmp`。
  - 修改 `.gitattributes`：新增 `*.png` / `*.jpg` / `*.ico` 为 binary，避免行尾转换改变图片。
  - 初始化 Git 仓库并创建首次提交（未设置远程，未推送）。
- 验证：
  - `git check-ignore -v` 确认 `mock_server.exe`、`mock_server.exe~`、`mock_server.db`、`*.log` 均被忽略。
  - `git status --short` 确认入库文件清单，无运行产物、无临时截图、无 `_ui_review/`。
  - 逐张查看截图：无窗口遮罩，页面渲染完整，缓存/日志有演示数据。
  - 临时实例、临时库与临时 Chrome profile 已停止并删除。
- 遗留：
  - 仓库尚无远程地址，推送需用户自行 `git remote add origin …`。
  - GitHub Actions 只在推送后运行，本地未模拟 CI。
  - 截图需在界面明显改动后手动重新生成（步骤见 `docs/SCREENSHOTS.md`）。

## 2026-12-12 22:50 — 前端视觉巡检与布局修复
- 执行者：Buffy（Freebuff 编码代理）
- 目标：逐页在浏览器里做视觉检查，修掉挤压、错位、重复与信息密度问题，让界面好用同时美观（不改后端行为）。
- 改动：
  - 修改 `web/style.css`：筛选栏下拉框改为随内容宽度，不再各占一整行；日志统计卡改为 `auto-fit` 紧凑网格，宽屏一行 8 个、≤560px 变两列行内数字；编辑器下方两栏改为 1.7:1 并把「缓存与高级」放到左侧宽栏，缩小预览列底部空白；标题输入框加 hover/focus 底色与聚焦光环，明确可编辑；帮助页提示条改为顶部对齐；`eyebrow code` 不再强制大写；分组卡去掉 380px 宽度上限，铺满整行；≤560px 时筛选下拉两列排布。
  - 修改 `web/js/views/RulesView.js`：规则卡片删掉常驻「校验通过」徽章（只保留错误/警告），消除标题行换行与卡片高度不一致；收紧页头描述避免孤字换行；eyebrow「入口组织 · /redirect」改为「入口组织」。
  - 修改 `web/js/views/RuleEditor.js`：高级卡片里重复的「取消」改为指向底部固定工具栏的提示，删除按钮保留。
  - 修改 `web/js/views/CacheView.js`、`web/js/views/LogsView.js`：eyebrow 中文化（「SQLite · 响应缓存」「请求追踪」）。
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）。
- 验证：
  - `node --input-type=module --check`：4 个改动的 JS 文件通过。
  - `go build -o mock_server.exe .`：通过。
  - 临时实例（`127.0.0.1:18089` + 临时库）在浏览器（1280×900）逐页截图核对：规则、缓存、日志的筛选栏均单行；日志统计一行 8 个且整体高度明显下降；规则卡不再因徽章换行；分组卡铺满整行；编辑器下方右侧预览列空白收窄；标题输入聚焦有光环；帮助页提示条图标与首行对齐。
  - 390×844 截图核对：帮助页目录折行、卡片单列正常；规则页分组卡单列、按钮换行正常；日志页统计卡紧凑两列、筛选项两列、列表更早出现在首屏。
  - 清理：停止临时实例、删除临时库与 `_ui_review/` 截图。
- 遗留：
  - 编辑器右侧预览列底部仍有空白（已由约 400px 收窄，未做等高拉伸）。
  - ≤820px 顶栏导航只剩图标，没有文字或 tooltip；未在真机触屏上验证。
  - 浏览器会缓存 `style.css`，更新后需硬刷新（页面本身带 `Cache-Control: no-cache`）。

## 2026-12-12 22:40 — 前端可用性：新建模板、创建引导与规则复制
- 执行者：Buffy（Freebuff 编码代理）
- 目标：检查前端提示与操作便捷性，补齐新建规则时的说明/示例/复用入口。
- 改动：
  - 修改 `web/js/views/RulesView.js`：新建规则弹窗新增 4 个起步模板（空白 / JSON 接口缓存 / 带路径变量 / POST + JSON），选中后自动预填名称并带入编辑器；弹窗补「本服务请求 → 上游请求」说明；空状态增加帮助入口；复制规则时上游 URL 可保持原样（不再强制修改，原样时调用 API 不传 `upstream_url`）。
  - 修改 `web/js/views/RuleEditor.js`：新建规则顶部加可关闭的「三步创建一条规则」提示（含帮助入口）；顶部工具栏新增帮助按钮。
  - 修改 `web/style.css`：新增 `.template-grid` / `.template-card` / `.editor-tip` 样式与窄屏布局。
  - 修改 `web/js/views/HelpView.js`：快速开始补充起步模板与快速写入说明。
  - 修改 `README.md`：规则页描述与编辑器交互补充模板、创建提示、复制规则不强制改地址。
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）。
- 验证：
  - `node --input-type=module --check` 检查 3 个改动的 JS 文件：通过。
  - `go build -o mock_server.exe .`：通过。
  - 本地实例（`127.0.0.1:18087` + 临时库）在浏览器中实测：规则页渲染正常；新建弹窗显示 4 个模板与说明；选「带路径变量」后名称、`/api/user/${id}`、上游 `/users/${id}` 与示例值 42 均预填，变量映射 1/1 已映射；编辑器显示三步提示；复制规则弹窗在地址未改时按钮可用，创建后规则数 11→12。控制台无 JS 报错（仅一条静态资源 404）。
  - 清理：停止临时实例、删除临时库与截图。
- 遗留：
  - 未在窄屏/手机尺寸下逐项验证新模板布局（已加 720px 单列样式）。
  - 控制台有一条静态资源 404（未定位到具体文件，疑似 `favicon.ico`），不影响功能。

## 2026-12-12 22:15 — 全量代码扫描后的缺陷修复（管理端 CSRF、响应语义、展示与校验文案）
- 执行者：Buffy（Freebuff 编码代理）
- 目标：扫描全部 Go/Vue 代码，修复确认的缺陷并补回归测试；同步 README 与帮助页。
- 改动：
  - 修改 `internal/admin/admin.go`：新增 `adminSameOrigin`，`/admin/api/*` 的写操作（POST/PUT/DELETE）拒绝跨站请求（`Origin` 与 `Host`/`X-Forwarded-Host` 不一致或 `Sec-Fetch-Site: cross-site` 返回 403），防止其他网页借浏览器（含 Cookie 令牌）清缓存、改规则；静态页面响应加 `Cache-Control: no-cache`；`bodyText` 在截断切在多字节字符中间时去掉残缺字节再判定文本 / 二进制；`copyEntry` 写入 `ReqBodyTotal`。
  - 修改 `internal/proxy/proxy.go`：`writeResponse` 对 204/304 不写响应体、不带 `Content-Length`。
  - 修改 `internal/proxy/ws.go`：WebSocket 匹配改用 `loadRules()` 规则快照（复用缓存、跳过配置错误的规则），不再每次握手直接 `ListRules()`。
  - 修改 `internal/rule/validate2.go`：表单 Body 的字段错误标注为「表单」，不再误写成「Query」；`fieldLabel` 新增 `form`。
  - 修改 `internal/admin/fixes_test.go`：新增跨站写拒绝、静态页 no-cache、截断 Unicode 文本判定 3 个测试。
  - 修改 `internal/proxy/fixes_test.go`：新增 204/304 不写响应体测试。
  - 修改 `internal/rule/v2_test.go`：新增表单字段错误文案测试。
  - 修改 `README.md`：管理接口写操作同源限制、同名 Query/表单字段只取第一个值。
  - 修改 `web/js/views/HelpView.js`：帮助页补一句管理接口同源限制。
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）。
- 验证：
  - `go vet ./...`：0 告警。
  - `go test ./...`：全部包 ok。
  - `go build -o mock_server.exe .`：通过。
  - 黑盒（临时实例 `127.0.0.1:18080` + 临时库，已停止并清理）：`/admin/` 返回 200 且带 `Cache-Control: no-cache`；`POST /admin/api/flush` 带 `Origin: https://evil.example` 返回 403，同源与不带 Origin 均 200；`/redirect/mock/json` 首次 MISS、二次 HIT。
  - 未验证：浏览器内管理界面交互（未在真实浏览器中点按）；`/admin/` 页面源码未目视检查。
- 遗留：
  - 反向代理若把 Host 改写成内部地址，写操作需保留 `X-Forwarded-Host`（代码已兼容该头），或让代理转发原始 Host。
  - 同名 Query/表单字段只匹配第一个值的行为已写入 README，尚未改成支持多值。

## 2026-12-11 22:30 — 按分析报告逐条修复 P0/P1/P2 与部分 P3
- 执行者：Capy（deepseek/deepseek-v4.1-flash-ads）
- 目标：按 `docs/reports/2026-12-11/项目分析报告.md` §4 的批次 A/B/C，逐条修复报告中确认的缺陷，并补齐回归测试与文档。
- 改动：
  - 新增 `internal/admin/auth.go`：管理端可选令牌鉴权（Bearer / X-Admin-Token / Cookie），只拦截 `/admin/api/`，静态页面放行。
  - 新增 `internal/proxy/redact.go`：请求 Query 敏感参数打码（token、api_key、sign、password 等），含解析失败时的兜底打码。
  - 新增 `start-lan.bat`：局域网启动脚本，未设 `MOCK_ADMIN_TOKEN` 时打印警告。
  - 修改 `start.bat`：监听地址由 `0.0.0.0:19080` 改回 `127.0.0.1:8080`。
  - 修改 `main.go`：新增 `-admin-token`（默认读 `MOCK_ADMIN_TOKEN`）；抽出 `newMux`；新增 `startPurge`（启动清理一次 + 每 10 分钟清理过期缓存）；新增 `protectedNote` 启动提示；`http.Server` 补 `IdleTimeout`；更新 `-h` 帮助示例。
  - 修改 `internal/proxy/proxy.go`：上游响应体读取加超时预算（SSE 例外）并给出明确错误；`loadRules` 按 store 规则版本号缓存规则快照；singleflight 等待者记 `HIT`；`remoteIP` 改用 `net.SplitHostPort`；缓存入库与回放统一过滤 `Set-Cookie`（`cacheableHeaders`）；`storeEntry` 记录请求体原始长度；日志写打码后的 Query；删除死代码 `methodMatch`、`copyHeaders`。
  - 修改 `internal/proxy/ws.go`：WS 日志 Query 打码；录制回写改为只更新 `ws_spec`。
  - 修改 `internal/admin/admin.go`：新建规则缺省 `enabled=true`；`PUT` 以现有规则为底合并（未提供的字段不再被清零）；列表校验结果按规则版本缓存；缓存详情按 `req_body_size` 标注 `req_body_truncated`。
  - 修改 `internal/store/store.go`：新增 `RuleGeneration`/`bumpRules`、`UpdateRuleWS`、`PurgeExpired`、`likePattern`（LIKE 转义）；新增列 `req_body_total`（建表 + `ensureColumns` + `PutEntry` + `entryCols`）；`PutEntry` 覆盖写入不再刷新 `created_at`。
  - 修改 `internal/rule/path2.go`：新增 `CompilePathTemplateCached`（进程内路径模板编译缓存）。
  - 修改 `internal/rule/match2.go`、`internal/rule/upstream.go`：已具备 mock/upstream 的规则不再被 `EnsureSpec` 改写，保证规则快照可跨请求并发共享；匹配改用缓存编译。
  - 修改 `web/js/api.js`：管理令牌支持（401 时提示输入、存 localStorage + Cookie，上传/下载请求同样带凭据）。
  - 修改 `web/js/views/HelpView.js`：帮助页补充「只让部分参数参与匹配（瓦片共享 token）」与局域网令牌说明。
  - 修改 `README.md`：令牌、端口脚本、超时语义、Query 打码、Set-Cookie、singleflight 记 HIT、瓦片 key_parts 用法、命令行参数与注意事项同步。
  - 修改 `.github/workflows/ci.yml`：CI 增加 gofmt 检查。
  - 新增测试：`main_test.go`、`internal/admin/fixes_test.go`、`internal/proxy/redact_test.go`、`internal/proxy/fixes_test.go`、`internal/store/fixes_test.go`、`internal/rule/cache_test.go`。
  - 修改 `docs/reports/2026-12-11/项目分析报告.md`：追加 §7 修复状态（逐条状态、验证证据、行为变化）。
  - 修改 `AGENT_LOG.md`：追加本记录。
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）。
- 验证：
  - `go build ./...`：通过。
  - `go vet ./...`：0 告警。
  - `gofmt -l .`：无输出。
  - `go test -count=1 ./...`：7 个包全部 ok（根包 + admin/builtin/proxy/rule/store/wsproto）。
  - `go test -race ./internal/proxy/ ./internal/rule/`：通过（规则快照跨请求共享无数据竞争）。
  - `node --input-type=module --check` 检查 `web/js/api.js`、`web/js/views/HelpView.js`：无语法错误。
  - 黑盒（隔离实例 `127.0.0.1:18099` + 临时库 + 本地 node 假上游 18098，21 项断言全通过）：
    - 令牌：无令牌 401、错误令牌 401、Bearer 200、X-Admin-Token 200、Cookie 200、`/admin/` 静态页 200、启动日志含「已启用管理令牌」。
    - 未传 `enabled` 新建规则返回 `enabled=true`、`cache_enabled=true` 且立即可命中 200。
    - 日志 Query 为 `page=2&token=%2A%2A%2A`，不含明文 token。
    - Set-Cookie：首次 MISS 带 `Set-Cookie`，二次 HIT 不带。
    - `PUT {"name":"renamed"}` 后其余字段（enabled/cache_enabled/upstream.base_url/local_path）保持不变。
    - key_parts 瓦片场景回归：token 变化命中同一缓存，z 变化重新回源。
    - 上游超时：上游发完响应头后挂起，2096ms 返回 502，错误信息为「读取上游响应体超时（超过 2s）」，缓存条目 0。
  - 清理：停止临时实例与假上游，删除 `.reviewtmp/`。
- 遗留：
  - 仍有两处需人工操作：当前正在运行的 `mock_server.exe`（平台托管实例）还是旧代码，需重启后新逻辑才生效；仓库根的 `*.db*`、旧 `*.log` 属本地运行产物，未删除。
  - 报告 §2 中 P3-2（SQLite 单连接串行）、P3-5（本地运行产物）、P3-6（命中率口径）本轮未改，原因写在报告 §7.1。
  - 未做浏览器端 UI 冒烟：本机无云端浏览器，仅做了前端模块语法检查、静态资源与接口黑盒验证。

## 2026-12-11 16:55 — 重新全量扫描并输出项目分析执行文档
- 执行者：Capy（deepseek/deepseek-v4.1-flash-ads）
- 目标：重新扫描当前代码库，梳理现状、缺陷与改进建议，产出一份可直接执行的计划文档，作为下一步修复依据。
- 改动：
  - 新增 `docs/reports/2026-12-11/项目分析报告.md`（现状与架构、缺陷清单 P0×2/P1×4/P2×9/P3×7、改进建议、批次 A/B/C 执行计划与验收标准、复现命令、与历史报告的关系）
  - 修改 `AGENT_LOG.md`：追加本记录
  - 未修改任何业务代码、前端、README、构建脚本与配置
- 验证：
  - `go build ./...`：通过
  - `go vet ./...`：0 告警
  - `gofmt -l .`：无输出
  - `go test -count=1 ./...`：admin/builtin/proxy/rule/store/wsproto 六包全部 ok
  - `go test -cover ./...`：proxy 80.1%、builtin 72.9%、wsproto 68.0%、admin 65.7%、rule 64.0%、store 42.5%（首次全量跑时 store 触发工具链 `gcBgMarkStartWorkers` 崩溃，单包重跑通过，判为本机资源问题）
  - `node --input-type=module --check` 逐个检查 `web/js/**`：无语法错误
  - 黑盒复现（隔离实例 `127.0.0.1:18099` + 临时库）：确认 `POST /admin/api/rules` 不传 `enabled` 时返回 `"enabled":false` 且该规则 404（`X-Cache: PASS`）；确认请求日志返回明文 `"query":"token=secret123"`
  - 清理：停止临时实例并删除 `.reviewtmp/` 临时目录与临时库
- 遗留：
  - 报告中 P1-3（`Set-Cookie` 写缓存并回放）与 P1-4（请求体 64KB 截断但标记恒为 false）为代码阅读推断，未做黑盒实测
  - §4 执行计划（批次 A 安全与正确性、B 体验与一致性、C 工程化）尚未执行，待确认后开工
  - 仓库根目录仍有运行产物 `mock_server.exe`、`mock_server.db*`、`mock_server.log`（旧版本日志）、`server.log`；`.gitignore` 已覆盖，本地未删

## 2026-11-25 11:41 — 修复代理子路径下的管理 API 并重新部署
- 执行者：Qoder Desktop Agent
- 目标：修复经 Server Manager 反向代理访问管理界面时 API 请求落到面板根路径的问题，并重新部署。
- 改动：
  - 修改 `web/js/api.js`：管理 API 基地址由 `/admin/api` 改为相对路径 `api`。
  - 修改 `web/js/views/CacheView.js`：缓存正文下载改为相对路径。
  - 修改 `web/js/views/HelpView.js`：帮助常见问题补充反向代理访问说明。
  - 修改 `README.md`：补充 `/admin/` 前缀与末尾斜杠的代理约定。
  - 修改 `ai-app.yaml`：清除已修复的问题与过期下一步。
  - 修改 `AGENT_LOG.md`：追加本记录。
  - 重新构建并替换 `mock_server.exe`（运行产物）。
- 验证：
  - `node --check web/js/api.js && node --check web/js/views/CacheView.js && node --check web/js/views/HelpView.js`：通过。
  - `go test ./...`：全部通过。
  - `go build -o mock_server.new.exe .`：成功。
  - 平台停止并启动应用：旧 PID 4264 停止，新 PID 43024 启动；健康检查 `healthy=true`，HTTP 200。
  - 代理页面、静态资源与管理 API：HTTP 200；页面内 `fetch('api/groups')` 实际请求 `…/proxy/ai-app_b3b3cf24/admin/api/groups`，返回 200、4 个分组。
  - 非空缓存正文：代理与直连均 HTTP 200，下载 160 字节。
  - 内置浏览器结构快照显示概览正常；截图未执行，因为当前内置浏览器视口隐藏。
- 遗留：
  - 应用 `auto_start=false`，面板或机器重启后仍需手动启动（既有配置，未改）。

## 2026-11-25 10:41 — 注册到 Server Manager 面板并接管运行
- 执行者：Qoder Desktop Agent
- 目标：按 http://localhost:19090/ai/skill.md 的交付协议，把当前 mock_server 服务注册到面板并验证可运行
- 改动：
  - 新增 `ai-app.yaml`（平台应用描述：Go/process、源码目录、端口 8090、健康检查 `/admin/api/groups`）
  - 修改 `AGENT_LOG.md`（追加本记录）
  - 重新构建 `mock_server.exe`（运行产物，不纳入版本控制）
  - 未修改业务代码、README 与前端
- 验证：
  - `go build -o mock_server.exe .`：成功
  - `POST /api/v1/agent/apps/app_b3b3cf24/start`：成功，PID 4264，status=running
  - `POST .../health`：healthy=true，HTTP 200（2ms）
  - 直连 `http://127.0.0.1:8090/admin/` 与 `/admin/api/groups`：均 200
  - 代理 `http://localhost:19090/proxy/ai-app_b3b3cf24/admin/`：200；页面内 `/admin/api` 绝对路径请求在面板根为 404
- 遗留：
  - 管理界面经平台代理访问时接口 404；需把 `web/js/api.js` 的 BASE 改为相对路径后重新构建
  - 应用 `auto_start=false`，面板/机器重启后需手动或由平台策略拉起
  - 8080 仍被其它进程占用，平台托管固定使用 8090

## 2026-10-31 20:44 — 全量接口验收与项目分析报告
- 执行者：OpenCode / DeepSeek V4.1 Flash Free
- 目标：完成项目分析、29 条管理 API 与代理/SSE/WS/CORS 全量接口测试，并输出可复用报告
- 改动：
  - 新增 `reports/tools/api_full_test.py`（全量验收脚本，288 条断言，含安全与隐私观察项）
  - 新增 `reports/2026-10-31/项目分析报告.md`（设计进度、测试结果、目标差异、改进建议、遗留风险）
  - 新增 `reports/2026-10-31/接口测试明细.md`（逐条用例结果）
  - 新增 `reports/2026-10-31/api_test_results.json`（原始结果与 236 条请求轨迹）
  - 新增 `reports/2026-10-31/static_asset_check.txt`（大静态资源长度校验）
  - 新增 `reports/README.md`（报告目录与复现约定）
  - 修改 `AGENT_LOG.md`（追加本记录）
  - 未修改业务代码、配置、构建脚本
- 验证：
  - `go test -count=1 ./...`：全部通过（main、cmd/demo-upstream 无测试文件）
  - `go vet ./...`：0 告警；`gofmt -l .`：无输出；`go mod verify`：all modules verified
  - `go test -count=1 -cover ./...`：admin 65.3%、builtin 72.9%、proxy 79.7%、rule 63.5%、store 42.8%、wsproto 68.0%；main/demo-upstream 因本机缺少 covdata 返回非零
  - 隔离实例 `127.0.0.1:18080` + 临时库执行 `python reports/tools/api_full_test.py`：284/288 通过（98.61%），4 失败
  - 失败项：M34 透传 5xx 被缓存后返回 500 HIT；SEC04 缓存请求头敏感值明文；SEC06 缓存搜索不支持规则名；SEC08 缓存列表 key_display 泄露敏感值
- 遗留：
  - 未修业务代码；P0 隐私（key_display/req_headers 脱敏）与透传 5xx 缓存语义待处理
  - 浏览器级 UI E2E 未完成：浏览器桥对大静态资源报长度不匹配，独立 HTTP 校验长度一致，已按工具限制记录
  - 历史审查其余未复验项仍按 `CODE_REVIEW_REPORT.md` 参考，不代表已修复

## 2026-10-31 16:55 — 建立 AI 修改记录制度
- 执行者：Qoder
- 目标：为项目补充 agent 约定，要求任一轮修改都留痕
- 改动：新增 `AGENTS.md`、`AGENT_LOG.md`
- 验证：仅新增文档，未改代码；未运行构建/测试
- 遗留：无