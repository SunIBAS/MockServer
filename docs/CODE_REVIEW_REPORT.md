# Mock Server 全量代码审查报告

- 审查日期：2026-10-27
- 审查范围：`main.go`、`cmd/demo-upstream`、`internal/{store,rule,proxy,admin}`（含测试）、`web/`（index.html、app.js、js/**、style.css）、`start.bat`、`README.md`，前后端交互契约逐一核对
- 审查方式：通读全部约 1.4 万行源码 + `go vet ./...` + `go test ./...` 实际运行验证 + 前后端契约交叉比对
- 本报告只记录问题与建议，未修改任何代码

## 总体结论

项目整体质量较好：分层清晰（store / rule / proxy / admin）、测试齐全（4 个包测试全部通过、`go vet` 无告警）、前端无 XSS 注入点（唯一的 `v-html` 均为静态图标或经转义的 JSON 高亮）、README 与 API 契约基本一致。发现的问题集中在**边界行为与文档不符**、**静默截断/静默失败**、**死代码与遗留文件**三类，没有发现会导致崩溃或安全漏洞的严重缺陷。

共记录 **30 项**：建议优先处理 3 项（P1），中期处理 10 项（P2），其余 17 项为低风险提示（P3）。

---

## P1 — 建议优先修复

### 1. 透传模式把失败响应（如 500）也写入缓存，可污染后续 HIT
- 位置：`internal/proxy/proxy.go:215-217`（对照正常模式 `proxy.go:248`）
- 现象：正常模式回源后只有 `cacheable(ru, res.status)` 通过才写缓存；透传模式 `storeEntry` 无任何状态码过滤，README（第 68 行）写的是"**成功后**把最新响应写入缓存备用"。
- 影响：透传期间上游返回 500 → 500 被写入缓存。此后同一规则切到拦截模式（`proxy.go:185-194` 读缓存无状态检查）或切回正常模式（`proxy.go:225-233` 同样不检查），该请求会以 `X-Cache: HIT` 返回缓存里的 500，且不会自动恢复。
- 建议：透传写缓存前加与正常模式一致的 `cacheable` 判断；或明确修改 README 表述为"无论成败都记录最新响应"并接受污染语义。

### 2. 读请求体失败时不写任何响应，客户端收到 200 空体
- 位置：`internal/proxy/proxy.go:117`，配合 `finish` 实现 `proxy.go:387-395`
- 现象：`readBody` 出错时调用 `h.finish(w, r, nil, "BYPASS", 500, start, ..., nil, ...)`，第 8 个参数 payload 为 `nil`；而 `finish` 只在 `payload != nil` 时才 `WriteHeader`/写 JSON。相比之下同函数中 413 分支传了 payload，能正常返回 413。
- 影响：读体失败（典型为客户端中断，但也包括其他 IO 错误）时 Go 会隐式返回 200 + 空 body，状态码 500 被吞掉；日志里记录的是 500，与客户端实际收到的不一致。
- 建议：该分支传入 `map[string]any{"error": ...}`，与其他错误分支对齐。

### 3. 归档请求体静默截断到 64KB，前端"已截断"徽标对请求体永远失效
- 位置：写入侧 `internal/proxy/proxy.go:295`（`snippet(data.Body, 64<<10)`）；展示侧 `internal/admin/admin.go:319-331`（`bodyDisplayLimit = 256<<10` 判定 truncated）
- 现象：请求体在入库时就被裁到 64KB；而管理端详情接口的 `req_body_truncated` 是按 256KB 阈值对**已截断后的数据**计算的，永远为 false。
- 影响：两个问题叠加——(a) 大于 64KB 的请求体被无声丢弃，缓存详情里看到的是裁剪后的内容且无任何提示；(b) 前端 `CacheView.js:292` 的"已截断"徽标对请求 Body 分支永远不会出现，形同虚设。响应体（32MB 上限、256KB 展示阈值）不存在此问题，但请求体没有对应提示。
- 建议：在 `PutEntry` 增加 `req_body_truncated` 标记（或记录原始长度）一路带到详情接口；或至少把截断行为写进 README。

---

## P2 — 中等问题

### 4. `web/app.js` 是约 838 行的死文件（旧版 UI），仍被打包发布
- 位置：`web/app.js`（全文件）
- 现象：`index.html` 只加载 `vue.global.prod.js` 与 `js/main.js`，全仓库（含 Go 代码、README）无任何地方引用 `app.js`。它是旧一代管理界面（旧 `{var}` 规则模型、无分组/模式概念），与当前行为不一致。
- 影响：因 `main.go:29` 的 `//go:embed web`，它被打进二进制并可通过 `/admin/app.js` 直接访问；对维护者是持续的误导源（我审查时也先读了它）。
- 建议：删除该文件（删除后重新 `go build`）。

### 5. 每个代理请求都全量重载规则并重新编译正则；所有 DB 访问串行在单连接上
- 位置：`internal/proxy/proxy.go:126`（每请求 `ListRules()`，含两个 LEFT JOIN 子查询，`store.go:373-394`）；`internal/rule/match2.go:68`（每请求每规则 `CompilePathTemplate`，重复编译正则）+ `EnsureSpec`；`internal/store/store.go:121`（`SetMaxOpenConns(1)`）；`internal/admin/admin.go:180-189`（listRules 每次对每条规则跑完整 `ValidateSpec`）
- 影响：作为本机调试工具可以接受，但规则数量增长或并发升高时这是吞吐上限，且代理请求与管理操作会在同一连接上互相排队。
- 建议：进程内缓存编译后的 Pattern（规则变更时失效）、代理热路径避免每次 EnsureSpec、必要时评估多连接 + `busy_timeout`。

### 6. 缓存/日志的 LIKE 搜索未转义 `%` 和 `_`
- 位置：`internal/store/store.go:737-738`（entries）、`store.go:841`（logs）
- 影响：搜索包含 `%`、_` 的字面量时按通配符解释（如搜 `100%` 会匹配大量无关条目）。功能性问题，非注入（参数化了）。
- 建议：转义 `%`/`_` 并加 `ESCAPE` 子句。

### 7. 缓存搜索框文案与后端能力不符
- 位置：`web/js/views/CacheView.js:167`、`web/js/views/RuleEditor.js:1381`（占位符"搜索 Key、目标 URL、规则名…"）vs `internal/store/store.go:737`（只搜 `key_display` 与 `key_hash`）
- 影响：用户搜目标 URL 或规则名永远搜不到。
- 建议：改文案，或后端把 `target_url`、`rule_name`（JOIN）纳入搜索。

### 8. 敏感 Header 打码口径不一致：X-Api-Key 等在缓存详情明文展示
- 位置：`internal/rule/upstream.go:22-25`（`sensitiveHeaders` 含 X-Token / X-Auth-Token / X-Api-Key，用于变量打码与默认缓存 Key）；`internal/proxy/proxy.go:470-484`（`redactHeaders` 只打码 Authorization / Cookie / Proxy-Authorization / Set-Cookie）
- 影响：同一批"敏感头"在变量快照里是 `***`，在缓存详情"请求 Headers"表格（`CacheView.js:301-305`）里却是明文。API Key 类凭据会落盘并在 UI 展示。
- 建议：统一两份名单（建议 `redactHeaders` 直接复用 `sensitiveHeaders`，另加 Set-Cookie）。

### 9. 请求日志的 Query 字段存原文，未做任何打码
- 位置：写入 `internal/proxy/proxy.go:400-403`（`Query: r.URL.RawQuery`）→ `internal/store/store.go:816`；展示 `LogsView.js`
- 影响：`?token=...`、`?api_key=...` 之类的值会明文落盘并显示在日志页。README 承诺的打码只覆盖"变量快照"（`Bindings.Snapshot`，`template2.go:129-142`），URL 查询串不在其列。属隐私弱化的边界情况，建议至少在 README 明示，或对命中"敏感命名"的 query 参数打码。

### 10. 表单字段的校验错误文案显示为"Query 字段"
- 位置：`internal/rule/validate2.go:453`（`validateBody` 的 form 分支复用 `validateFields(b.Fields, "query", ...)`）
- 影响：Body 表单里 Header 名非法、模板错误时，报错说"Query 字段 …"，用户会找错地方。
- 建议：给 `validateFields` 增加 kind（如 "form"）或包一层前缀。

### 11. 多值 Query / 表单字段只取第一个值
- 位置：匹配 `internal/rule/match2.go:98`（`vals[0]`）、表单 `match2.go:302`、缓存 Key `internal/rule/key.go:65`（`vs[0]`）
- 影响：`?a=1&a=2` 时 `a=2` 被忽略且不参与 Key 计算；文档未说明该行为。
- 建议：按 `strings.Join(vals, ",")` 之类规范化参与匹配与 Key，或文档明示"仅取首个值"。

### 12. 三处死代码
- `internal/proxy/proxy.go:426-433`（`methodMatch`）、`proxy.go:458-467`（`copyHeaders`）：无任何调用方（连测试都没有）。
- `internal/rule/template2.go:694-700`（`isASCIILetter`/`isVarRune`）：无调用方。
- **整个 `internal/rule/template.go`（212 行，v1 目标 URL 模板引擎 `ScanTemplate`/`Vars`/`ResolveTarget` 等）：运行时零引用，仅 `rule_test.go` 在测试它。** 新模型走 `template2.go`/`upstream.go`。建议连同其测试一起评估删除或明确标注 legacy。

### 13. 规则列表展示顺序与实际匹配顺序在"同优先级"时不一致
- 位置：展示 `web/js/views/RulesView.js:48-51`（同优先级按 `updated_at` 倒序）；实际匹配 `internal/store/store.go:380`（`ORDER BY priority ASC, created_at ASC`）
- 影响：两条同优先级规则都命中时，"列表里靠前的"未必是"实际生效的"，排查误路由时会被误导。
- 建议：前端排序改为与后端一致（priority, created_at），或后端排序加 updated_at 并以它为准。

---

## P3 — 低风险与提示

14. **删除操作无事务**：`store.DeleteRule`（`store.go:451-463`，先删缓存再删规则）、`DeleteGroup`（先 count 再 delete）非原子。中间失败会留下孤儿缓存条目或已空分组。概率低，影响轻。
15. **过期缓存无后台清理**：仅在被访问时惰性删除（`proxy.go:193`、`proxy.go:232`）。大量短 TTL 但不再被访问的条目会让 DB 持续膨胀，只能手动 flush。可加启动时/定时清理。
16. **`PutEntry` 覆盖时刷新 `created_at`**（`store.go:671-672`）：缓存列表按"创建时间"倒序时，被覆盖的条目会跳到最前，字段语义与名字不符（更像"最后写入时间"）。
17. **日志修剪计数器是包级全局**（`store.go:805`）：多 Store 实例共享，仅影响修剪节奏（每 50 条对齐），无害，但属隐性耦合。
18. **slug 冲突靠错误字符串匹配**（`store.go:528-530`，`strings.Contains(err.Error(), "UNIQUE constraint failed: groups.slug")`）：驱动文案变化会静默退化为 500。建议改用 `modernc.org/sqlite` 的错误码判断。
19. **DSN 未转义文件路径**（`store.go:114-115`）：`-db` 路径含 `?`、`#` 时会破坏 `file:` DSN 解析。
20. **singleflight 语义**（`proxy.go:82-103`）：等待者共享 leader 的响应与 `X-Forwarded-For`；leader 失败则全部失败；等待时长受 upstream-timeout 约束。属设计取舍，README 已声明"只回源一次"，无 bug，仅提示。
21. **HashKey 分隔符可被值内容携带**（`key.go:93-101`，0x1E）：构造性碰撞理论可行；同一规则 kv 数固定，实际风险极低。
22. **`remoteIP` 处理 IPv6 有误**（`proxy.go:493-498`）：`[::1]:5678` 会被切成 `[::1`，仅影响 XFF 追加值的展示。
23. **缓存会保存并回放上游 `Set-Cookie`**：`writeResponse`（`proxy.go:366-384`）不过滤；从缓存挑选"默认响应"时 `FALLBACK_SKIP_HEADERS`（`RuleEditor.js:12-14`）也不含 `set-cookie`，可能把一次登录会话的 Cookie 固化进默认响应。建议两处都过滤。
24. **调试台无法请求外部绝对 URL**：浏览器 CORS 会拦截（`api.js:73` 直接 `fetch(url)`），UI 无提示。可在输入绝对 URL 时提示"仅支持本服务入口 /redirect/…"。
25. **控制台 cURL 与实际请求不一致**：`sendConsole` 会自动补 Content-Type（`store.js:480-487`），`buildCurl` 不补（`store.js:413-423`），复制的命令缺少该头。
26. **规则配置错误在代理热路径被静默跳过**（`proxy.go:138-142` `continue`，无日志）：规则页有校验徽标可兜底，但建议至少打一条启动外日志。
27. **仓库根目录混入运行产物**：`mock_server.db` / `mock_server.db-wal` / `mock_server.db-shm`（含使用数据）、`server.log`（内容是旧版本启动日志，与当前 `main.go` 输出已不符）、`mock_server.exe`（已核对为最新构建，无源码比它新）。建议加 `.gitignore` 并清理。
28. **管理端无鉴权 + 静态目录可列举**：README 已声明仅本机监听，保持提醒；`http.FileServer` 默认会列出 `/admin/js/` 等目录。
29. **前端依赖较新浏览器特性**：`replaceAll`、可选链、`structuredClone`、ES Module 等，无构建/无 polyfill，旧浏览器（IE、旧版 Edge）直接白屏。作为本地工具可接受。
30. **按字节截断展示文本**：`key.go:134-139` 的 `truncate` 按字节切，中文 Key 值可能截出半个字符（乱码一格），极低。

---

## 前后端交互契约核对结果（未发现断裂点）

以下逐项核对均一致，列出以证明覆盖面：

- `web/js/api.js` 的 17 个方法与 `admin.go:28-44` 注册的 17 条路由一一对应（方法、路径、参数、请求体字段名全部匹配）。
- 校验报告 `ValidationReport` 的 `valid/errors/warnings/variables/sample/upstream/summary/example/vars` 与 `RuleEditor.js` 的消费完全对齐；`validateRule` 在未选分组时返回 `{valid:false, error, errors}` 的兜底（`admin.go:284-290`）前端能正确显示。
- `ListLogs` 返回的 `{total, items, counts}` 与前端分页、计数按钮（`counts[c.key.toLowerCase()]` ↔ `LogCounts` 的 json tag `hit/miss/bypass/pass/passthrough/fallback/errors`）匹配；entries 的 `{total, items}` 同。
- 规则编辑器的 `normalizeDraft → buildPayload` 不会丢数据：v2 之外的字段由 `SyncLegacyFields`（`spec.go:147-168`）在保存时重新生成 `local_path/target_url/methods/query_mode`，旧字段不会因前端不发送而被清空（已核对 `store.UpdateRule` 的写入列）。
- `toggleRule` PUT 整个列表对象（含 `valid/entry_count` 等服务端字段）——服务端 JSON 反序列化忽略未知字段，无副作用。
- 缓存跳转链路闭环：控制台 `X-Cache-Key` → `openCacheEntry` → hash 路由 → `CacheView` 的 `cacheJump` watch → 详情抽屉。
- 前端 slug 校验正则（`GroupsView.js:65`）与后端 `store.ValidSlug`（`store.go:466-479`）规则等价（1-40 位、中划线不在首尾）。
- XSS：全部插值走 Vue 转义；两处 `v-html`（`ui.js` JsonBlock、`icons.js`）内容均为静态或经 `escapeHTML` 的 JSON 高亮，未发现注入点。

## 构建与测试验证

- `go vet ./...`：0 告警。
- `go test ./...`：`internal/store`、`internal/rule`、`internal/proxy`、`internal/admin` 全部通过。
- `mock_server.exe`（20:14 构建）比所有 Go/前端源文件新，与当前源码一致。
- `go.mod`：仅 `modernc.org/sqlite v1.61.0` 一个直接依赖，Go 1.26，无已知问题。

## 建议的处理顺序

1. P1 三项都是小改动（一个 payload 参数、一个 cacheable 判断、一个截断标记透传），收益直接。
2. P2 中先处理 #8（敏感头名单统一）与 #4（删除 app.js），其余按需。
3. P3 大多是记录在案即可，#27（清理运行产物）建议随手做。
