# AGENT_LOG

AI/代理每轮修改的项目记录。最新一条在最上方，只追加、不覆盖历史；格式与规则见 `AGENTS.md` 末节。

<!-- 新记录插入到本行下方 -->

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