# Mock Server · AI 接入指南

这份文档写给 AI 代理或脚本阅读。你可以用 HTTP 调用本服务的管理 API，完成：

1. 读取分组与规则；
2. 用 JSON 创建或修改规则；
3. 在创建前校验规则；
4. 发一次真实请求测试规则；
5. 查看缓存与日志，确认行为；
6. 导出 / 导入规则包。

文档本身也由服务提供：`GET /admin/ai.md`。默认地址是 `http://127.0.0.1:8080`，下文用 `BASE` 表示，例如 `BASE=http://127.0.0.1:8080`。

---

## 0. 最短流程

### 场景 A（推荐）：无后端纯模拟接口（前端联调 / Mock.js 模板）

```text
GET  BASE/admin/api/ai/schema              读取模板语法、占位符与 apply 请求结构
POST BASE/admin/api/ai/apply               一次声明分组 + 多条模拟接口（幂等创建/更新，内置校验与试渲染）
POST BASE/admin/api/ai/preview             可选：单独预览某段模板或某条规则的渲染结果
GET  BASE/redirect/{分组}{规则路径}         前端或 curl 直接调用，检查响应与 X-Cache
```

示例：一次建好分组 `cms` 和多条带动态模板、落盘开关与异常场景的模拟接口：

```json
POST BASE/admin/api/ai/apply
{
  "group": { "slug": "cms", "name": "后台管理" },
  "prune": false,
  "rules": [
    {
      "name": "用户列表",
      "method": "GET",
      "path": "/api/users",
      "persist": false,
      "delay_ms": 100,
      "template": {
        "code": 0,
        "data": {
          "page": "${int:page|1}",
          "total": 42,
          "list|10": [
            { "id|+1": 1001, "name": "@cname", "email": "@email", "role|1": ["admin", "editor", "viewer"] }
          ]
        }
      },
      "scenarios": [
        { "id": "empty", "name": "空列表", "status": 200, "template": { "code": 0, "data": { "page": 1, "total": 0, "list": [] } } },
        { "id": "unauth", "name": "未登录", "status": 401, "template": { "code": 401, "message": "登录已过期" } }
      ]
    },
    {
      "name": "用户详情",
      "method": "GET",
      "path": "/api/users/${id}",
      "persist": true,
      "cache_ttl": 300,
      "examples": { "id": "42" },
      "template": { "code": 0, "data": { "id": "${id}", "name": "@cname", "phone": "@phone", "created_at": "@datetime" } }
    }
  ]
}
```

- **`persist`（落盘开关）**：`false`（默认）每次请求实时生成新数据（适合验证码、随机列表）；`true` 首次生成后写入 SQLite 缓存，后续相同请求返回同一份数据（`X-Cache: HIT`），可配合 `cache_ttl` 设置过期秒数。
- **有状态 CRUD 数据集（`datasets` + `auto_crud`）**：当页面需要真实增删改查、分页（`page`/`pageSize`）、过滤（`?role=admin&status=active`）、搜索（`?search=xxx`）、排序（`?sort=-createdAt`）、必填校验（422）和唯一冲突（409）时，在 `ai/apply` 中声明 `datasets` 并配 `auto_crud` 即可自动生成 5 条 CRUD 接口并持久化到 SQLite；也可以直接写规则 JSON 的 `mock_response.dataset = {"name":"users","op":"list","envelope":"data"}` 手动绑定数据集操作。**只写 `template` 不会产生有状态数据**。调用 `POST BASE/admin/api/datasets/{id}/reset` 可随时重置回初始种子数据。数据集独立存在、可被多条规则按「分组 + 名称」共享；删除规则不会删除数据集，删除仍被规则引用的数据集需加 `?force=1`（否则返回 409 与 `bound_rules`）。数据集接口错误统一返回 `{"error":{"code":"...","message":"...","fields":{...}}}`。
- **如何修改数据集里的数据**：`PATCH /redirect/{分组}{路径}/${id}` 修改已存在记录（ID 不存在返回 404 `NOT_FOUND`）；或再次调用 `ai/apply` 更新 `seed_template` 并设置 `reset: true` 重新生成；或在管理台规则编辑器里直接修改该规则绑定的数据集名称/操作/信封等字段。
- **Mock.js 核心语法**：`list|10` / `list|5-15` / `list|${pageSize|10}`（动态数组展开）、`id|+1`（自增）、`role|1`（枚举挑选）、`age|18-60`（整数范围）、`price|10-99.2`（小数）、`active|1`（布尔）；占位符 `@cname/@name/@email/@phone/@uuid/@int(1,100)/@float/@iso/@iso_now/@datetime/@date/@url/@ip/@city/@address/@color/@image/@pick(...)`；变量 `${id}` / `${q|default}` / `${int:page|1}`（支持路径变量与 Query 参数）。完整清单见 `GET BASE/admin/api/ai/schema`。
- **数据集高级配置**：`datasets[]` 支持 `field_rules`（email/pattern/enum/min/max/len/int/date）、`unique_constraints`（组合唯一）、`patch_fields`（PATCH 白名单）、`conventions`（分页吸附/页码夹取/DELETE 204/小写错误码/冲突 422/主键前缀/创建默认值/插到最前/每日种子）、`derived_fields`（状态派生字段）；规则可通过 `dataset.preset` 支持无请求体的固定动作`patch`，以及按 Query 过滤批量更新的 `patch_all`。详见 3.7 节。
- **条件场景（无状态分支）**：规则 `mock_response.conditional_scenarios` 按 Query 缺失/非法、Header 缺失/存在自动选择命名场景（如缺 `range` 用默认 30 天、非法 `range` 返回 400、无 Token 返回 401），未设置 `active_scenario` 时按顺序匹配。详见 3.8 节。
- **轻量日期**：模板支持 `@date_ago(n[,iso|datetime])` 与 `@date_range(...)`，数据集支持 `conventions.daily_seed` 按天生成稳定种子。详见 3.9 节。
- **异常场景切换**：调用 `PUT BASE/admin/api/rules/{id}` 更新 `{"mock_response":{"active_scenario":"unauth"}}`（或 MCP 工具 `mock_switch_scenario`）或在管理界面规则卡片下拉框一键切换；即使绑定了有状态数据集，切到异常场景时也会优先返回异常场景。
- **MCP 协议直连**：支持 Streamable HTTP（`POST BASE/admin/mcp`）和 stdio（`mock_server.exe -mcp -db data/system.db`），内置 `mock_get_schema`、`mock_apply`、`mock_preview`、`mock_list_rules`、`mock_switch_scenario`、`mock_dataset_inspect`、`mock_dataset_reset`、`mock_recent_logs` 共 8 个工具。
- **管理界面「AI 提示词」**：顶部导航提供「自动识别项目并补全接口」（只需填分组名称，AI 扫描当前项目、比对已有规则并补建测试缺失接口）以及 CRUD、仪表盘、登录/鉴权、分页筛选、状态派生动作、批量已读等场景模板，填写分组名称（必填）与参数后生成完整提示词，可复制或手动选择；分组已存在时只提示不阻塞。

### 场景 B：带真实上游的缓存代理规则

```text
GET  BASE/admin/api/groups                 找分组（没有就 POST 建一个）
POST BASE/admin/api/rules/validate         提交规则 JSON，拿到 valid / errors / sample
POST BASE/admin/api/rules                  创建规则，拿到 id
GET  BASE/redirect/{分组}{规则路径}         按 sample 发请求，看 X-Cache
GET  BASE/admin/api/logs?limit=5           确认这次请求进了日志
```

建议顺序固定为「校验 → 创建 → 测试 → 看日志」。不要跳过校验。

---

## 1. 连接与权限

| 项目 | 说明 |
| --- | --- |
| 地址 | 默认 `http://127.0.0.1:8080`，端口取决于启动参数 `-addr` |
| 管理 API | 全部在 `BASE/admin/api/` 下，JSON 请求与响应，UTF-8 |
| 鉴权 | 默认无鉴权。服务设置 `MOCK_ADMIN_TOKEN` 或 `-admin-token` 后，所有 `/admin/api/*` 需要 `Authorization: Bearer <令牌>`（也接受 `X-Admin-Token`） |
| 同源限制 | 写操作（POST / PUT / DELETE）拒绝跨站请求：带 `Origin` 且与 `Host` 不一致，或带 `Sec-Fetch-Site: cross-site` 时返回 403。命令行与脚本不带 `Origin`，可以直接调用 |
| 错误格式 | 失败时返回 `{"error": "说明"}`。常见状态码：400 参数或校验失败、403 跨站、404 不存在、409 分组非空、500 服务端错误 |

如果服务不在本机，先确认能访问 `GET BASE/admin/api/stats`，再开始写规则。

**能访问到 BASE 才行**：默认地址是 `127.0.0.1`，只有运行在本机的 AI 工具、脚本或命令行代理能打开。网页版云端 AI 读不到 `127.0.0.1`，需要把服务放到它能访问的地址（例如内网 IP 或有鉴权的公网地址），并设置 `MOCK_ADMIN_TOKEN`。先用 `curl BASE/admin/api/stats` 验证连通性，再让 AI 动手。

---

## 2. 核心概念（写 JSON 前必须知道）

- **分组**：每条规则必须属于一个分组，标识 `slug` 只能用小写字母、数字、中划线（1–40 位）。
- **入口**：客户端实际请求的地址是 `BASE/redirect/{slug}{local_path}`。例如分组 `demo`、本地路径 `/users/${id}`，入口就是 `/redirect/demo/users/42`。
- **两侧请求**：`mock` 是客户端怎么调用（匹配与捕获变量）；`upstream` 是命中后怎么回源（使用变量）。变量用 `${name}`，两侧按名字对齐。
- **运行模式**：
  - `normal`：命中缓存直接返回，未命中回源并写缓存；
  - `passthrough`：每次都回源，并刷新缓存；
  - `intercept`：只读缓存，未命中返回 `fallback`；
  - `mock`：纯本地模拟，无需 `upstream`，按 `mock_response` 模板与命名场景生成数据；开启 `cache_enabled`（或 apply 中的 `persist: true`）即可落盘缓存。
- **优先级**：`priority` 数字越小越先匹配。
- **缓存**：`cache_enabled` 与 `cache_ttl`（秒，`0` = 永不过期）。新建规则默认关闭缓存，必须显式写 `true`。
- **变量校验**：默认要求「本服务捕获的变量」与「上游使用的变量」完全相等。只用于匹配、不传给上游的变量，要设置 `"allow_match_only": true`。
- **内置样例**：`builtin: true` 的规则不能删除（API 返回 400），可以停用或复制。

---

## 3. 规则 JSON

### 3.1 可写字段

```jsonc
{
  "name": "用户详情",              // 必填，≤ 80 字符
  "group_id": "…",                // group_id 与 group_slug 二选一
  "group_slug": "demo",
  "enabled": true,                // 不写就是 false，规则不会生效
  "priority": 10,
  "spec_version": 2,              // 新模型写 2
  "mode": "normal",               // normal / passthrough / intercept
  "sse_replay": "burst",          // burst / interval，仅 SSE
  "allow_match_only": false,

  "mock": {                       // 本服务请求：匹配与捕获
    "method": "GET",
    "path": "/users/${id}",
    "query":   [{ "name": "page", "value": "1" }],
    "headers": [{ "name": "X-Tenant", "value": "${tenant}" }],
    "body":    { "mode": "none" },
    "strict_query": false
  },

  "upstream": {                   // 上游请求：转发与构造
    "method": "GET",
    "base_url": "http://127.0.0.1:3000",
    "path": "/api/users/${id}",
    "query":   [],
    "headers": [{ "name": "X-Id", "value": "${id}" }],
    "body":    { "mode": "none" },
    "pass_query": false,
    "header_mode": "all"          // all / defined
  },

  "examples": { "id": "42", "tenant": "acme" },  // 校验与示例请求用的值
  "cache_enabled": true,
  "cache_ttl": 60,
  "cache_status": [],             // 只缓存这些状态码，空 = 全部 2xx
  "key_parts": [],                // 空 = 默认 Key

  "fallback": {                   // 可选，失败/拦截未命中时的默认响应
    "enabled": true,
    "status": 200,
    "content_type": "application/json",
    "headers": {},
    "body": "{\"ok\":false}"
  }
}
```

`body.mode`：

| 侧 | 可选值 | 说明 |
| --- | --- | --- |
| mock | `none` / `json` / `text` / `form` | `json` 用模板匹配，`strict` 为 `true` 时拒绝额外字段 |
| upstream | `none` / `passthrough` / `json` / `text` / `form` | `passthrough` 原样转发客户端 Body（仅上游可用） |

字段对象：`{"name":"…","value":"…","match":"exact|exists","optional":true}`。`match` 与 `optional` 只在本服务侧生效。

### 3.2 最简单：固定 JSON 接口 + 缓存

```json
{
  "name": "AI 示例 · 用户列表",
  "group_slug": "demo",
  "enabled": true,
  "spec_version": 2,
  "mode": "normal",
  "mock": { "method": "GET", "path": "/users", "body": { "mode": "none" } },
  "upstream": {
    "method": "GET",
    "base_url": "http://127.0.0.1:3000",
    "path": "/api/users",
    "body": { "mode": "none" }
  },
  "cache_enabled": true,
  "cache_ttl": 60
}
```

调用：`GET BASE/redirect/demo/users`。第一次 `X-Cache: MISS`，第二次 `HIT`。

### 3.3 路径变量

```json
{
  "name": "AI 示例 · 用户详情",
  "group_slug": "demo",
  "enabled": true,
  "spec_version": 2,
  "mock": { "method": "GET", "path": "/users/${id}", "body": { "mode": "none" } },
  "upstream": {
    "method": "GET",
    "base_url": "http://127.0.0.1:3000",
    "path": "/api/users/${id}",
    "body": { "mode": "none" }
  },
  "examples": { "id": "42" },
  "cache_enabled": true,
  "cache_ttl": 300
}
```

`${*rest}` 捕获剩余路径，只能放在本服务路径末尾。

### 3.4 变量只在匹配侧使用（token 不参与缓存）

```json
{
  "name": "AI 示例 · 带 token 的匹配",
  "group_slug": "demo",
  "enabled": true,
  "spec_version": 2,
  "allow_match_only": true,
  "mock": {
    "method": "GET",
    "path": "/tiles",
    "query": [{ "name": "token", "value": "${token}" }],
    "body": { "mode": "none" }
  },
  "upstream": {
    "method": "GET",
    "base_url": "http://127.0.0.1:3000",
    "path": "/tiles",
    "body": { "mode": "none" }
  },
  "examples": { "token": "abc" },
  "cache_enabled": true,
  "cache_ttl": 0
}
```

### 3.5 拦截模式 + 默认响应

```json
{
  "name": "AI 示例 · 拦截",
  "group_slug": "demo",
  "enabled": true,
  "spec_version": 2,
  "mode": "intercept",
  "mock": { "method": "GET", "path": "/offline", "body": { "mode": "none" } },
  "upstream": {
    "method": "GET",
    "base_url": "http://127.0.0.1:3000",
    "path": "/offline",
    "body": { "mode": "none" }
  },
  "fallback": {
    "enabled": true,
    "status": 200,
    "content_type": "application/json",
    "headers": {},
    "body": "{\"cached\":false,\"message\":\"离线模式\"}"
  },
  "cache_enabled": true,
  "cache_ttl": 0
}
```

### 3.6 WebSocket 回放

```json
{
  "name": "AI 示例 · WS 回放",
  "group_slug": "demo",
  "enabled": true,
  "spec_version": 2,
  "mode": "normal",
  "mock": { "method": "GET", "path": "/ws", "body": { "mode": "none" } },
  "upstream": {
    "method": "GET",
    "base_url": "ws://127.0.0.1:3000",
    "path": "/ws",
    "body": { "mode": "none" }
  },
  "ws": {
    "enabled": true,
    "unsolicited": [{ "kind": "text", "data": "欢迎连接", "delay_ms": 0 }],
    "groups": [
      {
        "name": "打招呼",
        "match": "exact",
        "value": "hi",
        "kind": "text",
        "frames": [{ "kind": "text", "data": "你好", "delay_ms": 0 }],
        "close": false
      }
    ]
  }
}
```

`match` 可为 `exact` / `contains` / `regex` / `json`（配合 `path` 点路径）。二进制帧的 `data` 用 Base64。

### 3.7 数据集高级配置（字段校验 / 约定 / 派生字段 / 固定动作）

`POST /admin/api/ai/apply` 的 `datasets[]` 除基础字段外还支持以下配置（手动写规则时对应的 `mock_response.dataset` 同样支持 `preset`）：

```json
{
  "name": "orders",
  "id_field": "id",
  "required_fields": ["name", "email", "status"],
  "field_rules": {
    "email": { "email": true },
    "code": { "pattern": "^[A-Z]{3}$" },
    "status": { "enum": ["invited", "paid", "cancelled"] },
    "score": { "min": 0, "max": 100 },
    "tag": { "len": 3 },
    "age": { "int": true },
    "birth": { "date": true }
  },
  "unique_fields": ["email"],
  "unique_constraints": [["name", "status"]],
  "patch_fields": ["name", "status", "read"],
  "conventions": {
    "page_size_options": [5, 10, 20, 50],
    "snap_page_size": true,
    "clamp_page": true,
    "delete_status": 204,
    "error_code_style": "lower",
    "conflict_status": 422,
    "id_prefix": "ORD-",
    "id_start": 1001,
    "id_type": "string",
    "create_defaults": { "status": "invited", "avatarUrl": null },
    "insert_at_front": true,
    "daily_seed": true
  },
  "derived_fields": [
    {
      "when": { "field": "status", "equals": "paid" },
      "set": { "paidAt": "@iso_now" },
      "clear": ["cancelledAt"],
      "else": { "clear": ["paidAt"] }
    }
  ]
}
```

- `field_rules`：create/update 时按字段校验，失败返回 422 与 `fields`；`patch_fields` 为空表示不限制，非空时 PATCH 白名单外的字段返回 422。
- `unique_constraints` 与 `unique_fields` 同时生效；冲突状态码由 `conventions.conflict_status` 控制（默认 409）。`error_code_style: "lower"` 时错误码变为 `validation_error` / `conflict` 等小写。
- `conventions` 全部可选：`snap_page_size` 让 `pageSize` 就近吸附到 `page_size_options`，`clamp_page` 让越界页码取最后一页，`delete_status` 控制 DELETE 状态码（如 204 无响应体），`id_prefix`/`id_start`/`id_type=string` 生成 `ORD-1001` 形式主键，`create_defaults` 补创建默认值，`insert_at_front` 新记录排最前，`daily_seed` 种子按天生成（当天稳定、跨天变化）。
- `derived_fields` 在 create/update/patch/patch_all 后按顺序计算：`when.field` 满足 `equals`（或 `not_equals`）时执行 `set`/`clear`，否则执行 `else`；`set` 的值支持 `@iso_now` 等占位符与 `${字段}`。
- `preset`（apply 规则的 `dataset.preset` 或规则 JSON 的 `mock_response.dataset.preset`）作为无请求体或局部请求体的默认 Body，用于无 Body 的固定动作：例如 `POST /:id/read` 绑定 `op:"patch", preset:{"read":true}`；`op:"patch_all"` 按 Query 精确过滤后批量更新，配合规则 `status:204` 返回空响应体。`patch_fields` 同样约束 preset 中的字段。

### 3.8 条件场景 conditional_scenarios（无状态分支）

`mock_response.conditional_scenarios` 在未手动设置 `active_scenario` 时按数组顺序匹配请求，命中第一条就使用对应命名场景；都未命中时走默认响应。设置了 `active_scenario` 时优先使用手动指定的场景。

```json
{
  "mock_response": {
    "status": 200,
    "template": { "range": 7 },
    "scenarios": [
      { "id": "unauth", "name": "未登录", "status": 401, "template": { "error": "unauthorized" } },
      { "id": "range-default", "name": "默认30天", "status": 200, "template": { "range": 30 } },
      { "id": "bad-range", "name": "非法范围", "status": 400, "template": { "error": "invalid range" } }
    ],
    "conditional_scenarios": [
      { "scenario": "unauth", "when": { "source": "header", "name": "Authorization", "op": "missing" } },
      { "scenario": "bad-range", "when": { "source": "query", "name": "range", "op": "invalid", "format": "int" } },
      { "scenario": "range-default", "when": { "source": "query", "name": "range", "op": "missing" } }
    ]
  }
}
```

- `source`：`query` 或 `header`；`op`：`missing`（缺失或为空）、`present`（存在且非空）、`invalid`（值格式校验失败）。
- `invalid` 的 `format`：`int` / `number` / `date` / `regex`（`regex` 需同时提供 `pattern`）。
- `ai/apply` 的规则对象可直接写 `scenarios` 与 `conditional_scenarios`；绑定了数据集的规则也支持条件场景，命中命名场景时优先返回场景，不再走数据集。

### 3.9 轻量日期占位符与每日种子

- `@date_ago(n)`：n 天前的日期 `YYYY-MM-DD`；第二参数可传 `iso`（RFC3339）或 `datetime`（`YYYY-MM-DD HH:MM:SS`），如 `@date_ago(3,iso)`。
- `@date_range`：默认在近 30 天（含今天）内随机取一天；`@date_range(n)` 在近 n 天（含今天）内取一天；`@date_range(2026-12-01,2026-12-31)` 在起止日期闭区间内取一天；也支持相对天数 `@date_range(-6,0)`。
- 占位符参数不能嵌套括号。数据集配置 `conventions.daily_seed: true` 后，`seed_template` 中的占位符按天生成一次，同一天内保持稳定、跨天会变化。

### 3.10 能力边界（AI 必读）

支持的轻量能力：
- 静态模板与 Mock.js 风格动态数据（无需后端、可落盘缓存）；
- SQLite 有状态 CRUD 数据集（分页/过滤/搜索/排序/必填/字段规则/组合唯一/PATCH 白名单/约定/派生字段/预设 Body/patch_all）；
- 无状态异常场景与条件场景（Query 缺失/非法、Header 有/无，按顺序匹配）；
- 真实上游缓存代理（normal/passthrough/intercept）、WebSocket 录制回放、SSE；
- 轻量日期占位符 `@date_ago(n)` / `@date_range` 与数据集每日种子。

不支持（不要假装实现）：
- 完整账号/登录态/权限/Token 校验与吊销（无会话状态机）；
- 跨数据表事务、订单与明细金额勾稽、真实业务规则引擎；
- 多表 JOIN / SQL 查询 / 聚合分析引擎（如 7/30/90 天哈希、环比同比）；
- 复杂业务状态机（订单流转、库存扣减并发一致性）。

替代做法：
- 登录态：用固定 Token + `conditional_scenarios`（Header missing/present）模拟 401/200，不签发或吊销；
- 跨表勾稽：把关联结果预生成为单表字段（如 `order.total` 与 `items` 一并落库），或每个接口各自声明数据集并保持种子一致；
- 统计/报表：模板生成合理随机值，或用 `seed_template` 预置多天数据 + list 过滤/排序/分页；需要固定数字时写静态 `template` 或用 `derived_fields`/`preset`；
- 业务状态流转：用 `derived_fields` 在 patch/update 时写时间戳或派生字段；复杂多步流程拆成多个接口/数据集并用测试脚本驱动；
- 日期筛选：参数合法性交给 `conditional_scenarios`；数据日期用 `@date_ago`/`@date_range` 或 `daily_seed`；
- 无法满足的业务规则：不要硬塞进数据集字段校验，改为在客户端/测试脚本里断言，或直接返回前端所需的最终响应形状。

`GET BASE/admin/api/ai/schema` 的 `capability_boundaries` 字段也会返回同样的列表。

---

## 4. 接口清单

### 4.1 分组

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/admin/api/groups` | 返回分组数组，含 `id`、`slug`、`name`、`rule_count` |
| POST | `/admin/api/groups` | `{"name":"演示","slug":"demo","description":"…"}`，返回 201 |
| PUT | `/admin/api/groups/{id}` | 更新名称、描述 |
| DELETE | `/admin/api/groups/{id}` | 分组内还有规则时返回 409 |

### 4.2 规则

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/admin/api/rules` | 返回规则**数组**（直接是 `[…]`，不是 `{"rules":[…]}`），含分组、模式、校验结果与缓存统计 |
| POST | `/admin/api/rules/validate` | 校验规则 JSON；请求体与创建相同；**总是返回 200**，看 `valid` |
| POST | `/admin/api/rules` | 创建规则，返回 201 与完整规则（含 `id`） |
| PUT | `/admin/api/rules/{id}` | 局部更新：只覆盖请求里出现的字段，其余保持原值 |
| DELETE | `/admin/api/rules/{id}` | 删除规则及其缓存；内置规则返回 400 |
| POST | `/admin/api/rules/{id}/duplicate` | 复制规则，可选 `{"name":"…","upstream_url":"…"}` |

校验响应示例：

```json
{
  "valid": false,
  "errors": ["变量 id 只在本服务侧出现，上游未使用"],
  "warnings": [],
  "variables": [
    { "name": "id", "sources": ["path:${id}"], "uses": [], "example": "42", "status": "error", "message": "上游未使用" }
  ],
  "sample": { "method": "GET", "url": "/redirect/demo/users/42" },
  "upstream": { "method": "GET", "url": "http://127.0.0.1:3000/api/users/42" },
  "summary": "1 个变量，0 个已映射，1 个错误"
}
```

`sample.url` 是入口路径（通常以 `/` 开头），拼上 `BASE` 就是可调用的测试地址：`curl "$BASE/redirect/demo/users/42"`。

### 4.3 缓存、日志、统计

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/admin/api/entries?rule_id=&q=&limit=&offset=` | 缓存列表 `{total, items}` |
| GET | `/admin/api/entries/{hash}` | 缓存详情（Key、变量、请求/响应快照） |
| PUT | `/admin/api/entries/{hash}` | 改响应内容（`status` / `content_type` / `body`） |
| DELETE | `/admin/api/entries/{hash}` | 删除单条缓存（含副本） |
| POST | `/admin/api/flush` | `{"rule_id":""}` 清空全部或指定规则缓存 |
| GET | `/admin/api/logs?limit=20&offset=0&q=&method=&cache=` | `{total, items, counts}` |
| DELETE | `/admin/api/logs` | 清空日志 |
| GET | `/admin/api/stats` | `{rules, groups, entries, total_bytes, hits, misses, hit_rate, …}` |

### 4.4 导入导出

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/admin/api/export` | `{"group_ids":[…],"rule_ids":[…]}`；省略字段 = 全选；返回 `redirect.pack` JSON（含缓存与副本） |
| POST | `/admin/api/import` | 请求体是整个 pack 文件；分组按 slug 复用，规则按「分组+路径+方法」去重更新 |

---

## 5. 测试规则

规则创建后，按下面任一方式验证：

**方式 A：用校验给出的示例请求**

```bash
curl -i "http://127.0.0.1:8080/redirect/demo/users/42"
```

**方式 B：看缓存状态**

```bash
curl -s -D - -o /dev/null "http://127.0.0.1:8080/redirect/demo/users"
# 第一次：X-Cache: MISS
# 第二次：X-Cache: HIT
```

`X-Cache` 的可能值：`MISS`（回源并写缓存）、`HIT`（命中）、`MOCK`（纯模拟模式本地生成）、`BYPASS`（规则关了缓存或 Key 缺项）、`PASSTHROUGH`（透传回源）、`FALLBACK`（回源失败/拦截未命中，返回默认响应）、`PASS`（没有规则匹配，404）。

**方式 C：查日志确认**

```bash
curl -s "http://127.0.0.1:8080/admin/api/logs?limit=5"
```

日志里能看到 `cache`、`status`、`duration_ms`、命中的 `rule_id` 与变量。

**方式 D：直接改缓存内容再回放**

`PUT /admin/api/entries/{hash}` 修改状态码与响应体，下一次请求会返回新内容。适合让 AI 构造边界数据。

---

## 6. 安全与边界

- **不要删除内置样例**：`builtin: true` 的规则删除会失败；需要不同行为时复制一份。
- **删除前先确认**：`DELETE /admin/api/rules/{id}`、`POST /admin/api/flush`、`DELETE /admin/api/logs` 都是破坏性操作。真机上先问用户，或只操作自己创建的规则。
- **不要改生产库**：如果用户在用真实数据，建议用 `-db /tmp/ai-test.db` 启动一个临时实例试验。
- **不要写密钥**：演示值用 `example` 字段；`Authorization`、`Cookie` 等凭据在展示时会打码，但缓存 Key 使用原值。
- **路径限制**：规则路径不能以 `/admin` 开头（管理端保留前缀）。
- **方法限制**：本服务或上游为 GET/HEAD 时不能配置 Body。
- **变量匹配**：默认要求两侧变量完全一致；只想匹配不转发时，把 `allow_match_only` 设为 `true`，否则校验会报错。
- **能力边界**：只做轻量无状态模拟与被动数据持久化，不实现真实登录会话/权限、跨表事务、JOIN/SQL 聚合或复杂业务状态机；完整清单与替代做法见 3.10 节与 `/admin/api/ai/schema` 的 `capability_boundaries`。

---

## 7. 可直接交给 AI 的提示词

```text
请阅读 <BASE>/admin/ai.md，按文档操作这个 Mock Server。
目标：<用一句话描述你要的接口，例如「把 /redirect/demo/users/42 固定返回一段 JSON，并缓存 5 分钟」>。
要求：
1. 先 GET /admin/api/groups 找分组，没有合适的就新建；
2. 先用 POST /admin/api/rules/validate 校验，valid=true 再创建；
3. 创建后用示例地址实际请求一次，把状态码、X-Cache 和响应体发给我；
4. 不要删除内置规则，不要清空全部缓存或日志；
5. 只使用文档 3.10 节列出的轻量能力，不实现真实登录会话/权限、跨表事务、JOIN/SQL 聚合或复杂业务状态机；
6. 最后给出规则入口和一条 curl 命令。
```

管理界面顶部导航的「AI 提示词」页提供可直接填表生成的场景模板（默认的「自动识别项目并补全接口」只需填分组名称：AI 扫描当前项目整理接口清单，调用 `GET /admin/api/groups` 与 `GET /admin/api/rules` 比对已有规则，只对缺失接口调用 `ai/apply` 补建并实际请求验证后汇总；另有 CRUD、仪表盘、登录/鉴权、分页筛选、状态派生动作、批量已读），分组名称为必填项，分组已存在时只提示不阻塞。

---

## 8. 常见失败与修正

| 现象 | 原因 | 修正 |
| --- | --- | --- |
| 400「请先选择规则分组」 | 没传 `group_id` / `group_slug`，或 slug 不存在 | 先建分组，或改用 `group_id` |
| 400「变量 x 只在上游出现」 | 上游用了未捕获的变量 | 在 `mock` 侧捕获，或用常量 |
| 400「变量 x 只在本服务出现」 | 捕获后上游没用 | 上游使用该变量，或设 `"allow_match_only": true` |
| 400「GET/HEAD 不能配置 Body」 | 方法不允许 Body | 改用 POST，或把 `body.mode` 设为 `none` |
| 403「拒绝跨站请求」 | 浏览器页面跨站调用写接口 | 用 curl / 脚本，或在管理界面内操作 |
| 创建成功但请求返回 404 `PASS` | 路径或分组不匹配入口 | 入口是 `/redirect/{slug}{path}`，核对大小写与方法 |
| 一直 `MISS` 不 `HIT` | 缓存关闭，或 Key 每次不同（Header/Body 参与） | 打开 `cache_enabled`，检查 `key_parts` 与透传 Header |
