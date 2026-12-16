# Mock Server — 双请求模型缓存代理与 AI 友好 Mock 服务

**简体中文** | [English](README.en.md)

![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![SQLite](https://img.shields.io/badge/SQLite-Pure%20Go%20(No%20CGO)-003B57?logo=sqlite&logoColor=white)
![Vue 3](https://img.shields.io/badge/Admin%20UI-Vue%203%20Embedded-4FC08D?logo=vuedotjs&logoColor=white)
![MCP](https://img.shields.io/badge/MCP-JSON--RPC%202.0-6E56CF)
![License](https://img.shields.io/badge/License-MIT-green)
![CI](https://github.com/SunIBAS/MockServer/actions/workflows/ci.yml/badge.svg)

**Mock Server** 是一个用 Go 编写的单文件本地缓存代理与 Mock 服务，开箱即用、零外部依赖（纯 Go SQLite + 内嵌 Vue 3 管理台）。

它既可以作为**高精度 HTTP / SSE / WebSocket 缓存代理**（支持双请求编排、缓存编辑、多版本副本、在线回放），也可以作为**无需上游的纯模拟后端**（支持 Mock.js 风格模板、SQLite 有状态 CRUD 数据集、多场景切换、AI 声明式接口与 MCP 协议接入）。

---

## 目录

- [核心亮点](#核心亮点)
- [工作原理与架构](#工作原理与架构)
- [界面预览](#界面预览)
- [快速开始](#快速开始)
- [核心功能详解](#核心功能详解)
  - [1. 分组与统一入口](#1-分组与统一入口)
  - [2. 双请求模型与变量系统](#2-双请求模型与变量系统)
  - [3. 四种运行模式与默认响应](#3-四种运行模式与默认响应)
  - [4. 纯模拟模式与 Mock.js 模板引擎](#4-纯模拟模式与-mockjs-模板引擎)
  - [5. 有状态 CRUD 数据集与关联关系](#5-有状态-crud-数据集与关联关系)
  - [6. 缓存管理、版本副本与 SSE 流式回放](#6-缓存管理版本副本与-sse-流式回放)
  - [7. WebSocket 录制与回放](#7-websocket-录制与回放)
  - [8. 任意跨域（CORS）](#8-任意跨域cors)
  - [9. 内置测试样例（`/redirect/mock`）](#9-内置测试样例redirectmock)
  - [10. AI 接入与 MCP Server](#10-ai-接入与-mcp-server)
  - [11. 多 SQLite 存储、在线迁移与导入导出](#11-多-sqlite-存储在线迁移与导入导出)
  - [12. 管理界面全景](#12-管理界面全景)
- [命令行参数与端口配置](#命令行参数与端口配置)
- [管理 REST API 速查](#管理-rest-api-速查)
- [项目结构与技术栈](#项目结构与技术栈)
- [文档索引与注意事项](#文档索引与注意事项)

---

## 核心亮点

- **双请求编排模型**：每条规则同时定义「本服务请求（匹配与捕获）」和「上游请求（转发与构造）」，通过 `${变量名}` 按名称对齐，支持跨位置映射（如 Path → Header、Body → Query）与跨方法转换（如 `GET → POST`）。
- **四种运行模式**：`normal`（正常缓存）、`passthrough`（透传并刷新缓存）、`intercept`（纯缓存拦截 + 默认响应）、`mock`（无上游本地生成），按规则粒度随时切换。
- **Mock.js 风格引擎 + 有状态 CRUD 数据集**：支持规则键语法、30+ 内置占位符、条件场景自动切换；基于 SQLite 的数据集支持 `auto_crud` 一键生成分页/过滤/搜索/排序/增删改查 5 接口，以及字段校验、组合唯一、派生字段与批量操作。
- **深度可编辑缓存与多版本副本**：文本/JSON/数值直接编辑、二进制文件整包替换、SSE 逐事件编辑与延迟调整；每条缓存可维护多个版本副本并拖拽排序，实时切换回放版本；支持按 Key 预览并批量清理、按新变量复制缓存。
- **SSE 与 WebSocket 录制回放**：SSE 自动逐事件录制并支持 `burst` / `interval` 回放；WebSocket 一键透传录制对话组，切回正常/拦截即可稳定本地回放。
- **AI 原生协作与 MCP 支持**：内嵌 `/admin/ai.md` 接口指南、管理台「AI 提示词」7 套场景模板、声明式批量接口 `POST /admin/api/ai/apply`，以及原生 MCP Server（Streamable HTTP `/admin/mcp` 与 stdio `-mcp` 模式，内置 8 个工具）。
- **多 SQLite 存储与安全迁移**：系统库与缓存库分离，支持在任意磁盘路径新建缓存库并按分组绑定，内置四阶段幂等迁移（复制 → 校验 → 切绑 → 清理）与中断恢复。
- **零门槛单文件交付**：前端 Vue 3 管理台通过 `//go:embed web` 编译进二进制，无需 Node/npm，离线可用；代理入口默认支持任意跨域（含 `credentials` 与私有网络预检）。

---

## 工作原理与架构

### 系统整体架构

```mermaid
flowchart TB
    Client["前端应用 / curl / 移动端 / WS 客户端"]
    AITool["AI 代理 / Claude / Cursor / Codex"]
    Browser["浏览器管理台 /admin/"]

    subgraph Server["Mock Server（单文件 Go 进程）"]
        CORS["CORS 中间件（任意 Origin + 预检直出 204）"]
        Proxy["代理与模拟引擎 internal/proxy\nsingleflight · 转发 · 缓存回放 · SSE · WS"]
        Rule["规则引擎 internal/rule\n双请求匹配 · 变量映射 · 校验 · 缓存 Key"]
        MockGen["模板引擎 internal/mockgen\nMock.js 语法 · 占位符 · 条件场景"]
        Dataset["数据集引擎 internal/dataset\n分页 · 过滤 · 校验 · 派生字段 · CRUD"]
        Admin["管理 REST API & 内嵌前端\ninternal/admin + web/"]
        MCP["MCP Server internal/mcp\n/admin/mcp (HTTP) & -mcp (stdio)"]
        Builtin["内置虚拟上游 builtin.mock\n10 条开箱即用演示样例"]
    end

    subgraph Storage["多 SQLite 持久化（WAL 模式，纯 Go 无 CGO）"]
        SysDB[("系统库 system.db\n分组 · 规则 · 数据集 · 日志 · 设置")]
        CacheDB1[("默认缓存库 cache.db\n缓存条目 · 响应版本副本")]
        CacheDBN[("扩展缓存库（任意磁盘路径）\n按分组绑定 · 四阶段安全迁移")]
    end

    Upstream["真实上游服务（HTTP / SSE / WS）"]

    Client -->|"HTTP / SSE / WebSocket\n/redirect/{group}/{path}"| CORS --> Proxy
    Browser --> Admin
    AITool -->|"REST / ai.md / MCP"| Admin
    AITool -->|"JSON-RPC 2.0"| MCP

    Proxy --> Rule
    Proxy --> MockGen
    Proxy --> Dataset
    Proxy --> Builtin
    Proxy -->|"normal / passthrough"| Upstream

    Admin --> SysDB
    Admin --> CacheDB1
    Admin --> CacheDBN
    MCP --> Admin
    Proxy --> SysDB
    Proxy --> CacheDB1
    Proxy --> CacheDBN
```

### 双请求模型与 `${变量}` 映射

每条规则将「对外暴露的调用方式」与「发往上游的真实请求」解耦，通过同名 `${变量}` 自由搬运数据：

```mermaid
flowchart LR
    subgraph Local["本服务请求（捕获侧）"]
        L1["Method: GET"]
        L2["Path: /api/items/${id}"]
        L3["Query: lang=${lang}"]
        L4["Header: X-Tenant: ${tenant}"]
    end

    subgraph Map["变量映射与校验"]
        V1["${id}"]
        V2["${lang}"]
        V3["${tenant}"]
    end

    subgraph Up["上游请求（使用侧）"]
        U1["Method: POST"]
        U2["Path: /v1/${tenant}/detail"]
        U3["Header: X-Item-Id: ${id}"]
        U4["JSON Body: { locale: '${lang}' }"]
    end

    L2 --> V1 --> U3
    L3 --> V2 --> U4
    L4 --> V3 --> U2
```

### 四种运行模式流转

```mermaid
flowchart TD
    Req["收到请求 /redirect/{group}/{path}"] --> Match{"匹配到启用规则?"}
    Match -->|"否"| Pass["返回 404\nX-Cache: PASS"]
    Match -->|"是"| Mode{"规则运行模式"}

    Mode -->|"normal（正常）"| NCache{"开启缓存且命中?"}
    NCache -->|"是（有效且非5xx或有生效副本）"| NHit["返回缓存/生效副本\nX-Cache: HIT"]
    NCache -->|"否"| NUp["回源上游（singleflight 去重）"]
    NUp -->|"成功"| NWrite["按状态码写缓存\nX-Cache: MISS / BYPASS"]
    NUp -->|"失败或 5xx"| Fall["启用默认响应? → 返回默认响应 (FALLBACK)\n否则返回原始错误 / 502"]

    Mode -->|"passthrough（透传）"| PUp["直接回源上游"]
    PUp -->|"成功"| PWrite["刷新源本缓存（保留副本）\nX-Cache: PASSTHROUGH"]
    PUp -->|"失败或 5xx"| Fall

    Mode -->|"intercept（拦截）"| ICache{"命中缓存?"}
    ICache -->|"是"| IHit["返回缓存/生效副本\nX-Cache: HIT"]
    ICache -->|"否"| Fall

    Mode -->|"mock（纯模拟）"| MType{"绑定数据集?"}
    MType -->|"是（非异常场景）"| MDS["读写 SQLite 数据集 CRUD\nX-Cache: MOCK"]
    MType -->|"否 / 异常场景"| MGen["条件场景解析 + Mock.js 模板生成\n开启缓存则落盘 (MOCK / HIT)"]
```

---

## 界面预览

启动后访问 **`http://127.0.0.1:8080/admin/`**。界面已通过 `go:embed` 内嵌进二进制，无需 Node 或独立静态服务器。管理界面支持中文 / English，点击右上角 **EN / 中文** 即可切换，选择保存在浏览器本地，不会影响规则与数据。

### 代理、调试与可观测性

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/overview.png" alt="概览页"></td>
    <td width="50%"><img src="docs/screenshots/console.png" alt="调试台"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>概览</b>：监听地址、命中率圆环、缓存体积与最近请求</sub></td>
    <td align="center"><sub><b>调试台</b>：类 Postman 调试、模板填参、历史快照与 cURL 复制</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/rules.png" alt="规则页"></td>
    <td width="50%"><img src="docs/screenshots/rule-editor.png" alt="规则编辑器"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>规则与分组</b>：分组卡片筛选、运行模式快切、WS 标记与缓存统计</sub></td>
    <td align="center"><sub><b>规则编辑器</b>：双请求构建器、${} 补全、变量高亮与实时校验</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/cache.png" alt="缓存页"></td>
    <td width="50%"><img src="docs/screenshots/logs.png" alt="日志页"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>缓存管理</b>：Key 组成、版本副本、占用统计与按 Key 批量清理</sub></td>
    <td align="center"><sub><b>请求日志</b>：8 类状态统计、筛选分页、重放与缓存跳转</sub></td>
  </tr>
</table>

### AI 协作、有状态数据与多库存储

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/prompts.png" alt="AI 提示词页"></td>
    <td width="50%"><img src="docs/screenshots/datasets.png" alt="有状态数据集页"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>AI 提示词</b>：7 套内置场景模板，填分组名实时生成可执行提示词</sub></td>
    <td align="center"><sub><b>数据集</b>：有状态 CRUD 数据集元信息、绑定规则、数据预览与一键重置</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/relations.png" alt="关联关系页"></td>
    <td width="50%"><img src="docs/screenshots/settings.png" alt="设置与多库存储页"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>关联关系</b>：规则 ↔ 数据集多对一视图，缺失引用一键按规则重建</sub></td>
    <td align="center"><sub><b>设置</b>：运行配置、任意路径新建缓存库、分组绑库迁移与合并 WAL</sub></td>
  </tr>
</table>

> 更多截图（缓存详情与版本副本、新建规则模板、编辑器下半部分、帮助中心、AI 接入、移动端布局）见 **[docs/SCREENSHOTS.md](docs/SCREENSHOTS.md)**。

---

## 快速开始

### 1. 构建与运行

```bat
:: 方式一：双击根目录 build-start.bat（重新编译 bin\mock_server.exe 并重启，等价于 scripts\restart.bat）
:: 方式二：双击 scripts\build.bat（仅编译到 bin\mock_server.exe，不启动）
:: 方式三：双击 scripts\start.bat（直接运行已有可执行文件）
:: 方式四：命令行直接运行
go run .
:: 或编译后运行单文件
go build -o bin\mock_server.exe .
bin\mock_server.exe
```

默认监听 **`127.0.0.1:8080`**（仅本机回环，不触发 Windows 防火墙弹窗）：

- 管理界面：<http://127.0.0.1:8080/admin/>
- AI 接口指南：<http://127.0.0.1:8080/admin/ai.md>
- 局域网访问：设置令牌后双击 `scripts\start-lan.bat`，或运行 `bin\mock_server.exe -addr 0.0.0.0:8080`
- 查看全部参数：`bin\mock_server.exe -h`

> **监听地址与数据库优先级**：
> - 监听地址：`命令行显式 -addr` > `管理台「设置」保存的地址` > `默认 127.0.0.1:8080`。`scripts\start.bat` 与 `scripts\restart.bat` 不强制传 `-addr`，因此设置页保存的地址重启后会生效；`scripts\start-lan.bat` 固定显式传入 `0.0.0.0:8080`。
> - 数据库落点：无参数直接运行时 `-db` 默认 `data\system.db`，默认缓存库为同目录 `data\cache.db`。脚本在检测到旧版单库 `data\mock_server.db`（且无 `system.db`）时自动兼容传入，首次启动会自动将缓存拆分平移至 `data\cache.db`。

### 2. 30 秒体验

服务首次启动会自动写入 `/redirect/mock`（10 条内置样例）和 `/redirect/demo`（示例分组）。无需额外上游即可立刻测试：

```bash
# 1) 体验内置 JSON 缓存（首次 MISS，第二次 HIT 且 nonce 保持不变）
curl -i http://127.0.0.1:8080/redirect/mock/json
curl -i http://127.0.0.1:8080/redirect/mock/json

# 2) 体验 SSE 流式录制与回放
curl -N http://127.0.0.1:8080/redirect/mock/sse

# 3) 也可以启动自带演示上游验证外部转发
go run ./cmd/demo-upstream
curl -i http://127.0.0.1:8080/redirect/demo/api/3000/0/0/1
```

也可以直接在管理界面「调试台」中发起请求，实时查看 `X-Cache`、耗时、响应头与缓存 Key。

### 3. 局域网共享安全（必须设置令牌）

`/admin/api/*` 与 `/admin/mcp` 默认无鉴权以提供零门槛本机体验。**暴露到局域网前请务必设置管理令牌**：

```bat
set MOCK_ADMIN_TOKEN=换成你自己的强口令
scripts\start-lan.bat
```

- 设置令牌后（或通过 `-admin-token` / 设置页配置），管理接口与 MCP HTTP 入口均需携带 `Authorization: Bearer <token>`（同时支持 `X-Admin-Token` 头或 Cookie）；浏览器打开管理台会自动弹窗要求输入并记住。
- `/admin/api/*` 的所有写操作（`POST` / `PUT` / `DELETE`）强制同源保护：若浏览器携带跨站 `Origin` 或 `Sec-Fetch-Site: cross-site` 将直接返回 `403`，防止其他网页借浏览器 Cookie 修改规则或清空缓存；`curl` 与本地脚本不受影响。

---

## 核心功能详解

### 1. 分组与统一入口

所有规则必须归属于一个分组，对外暴露的代理路径统一为：

```text
/redirect/{分组标识}{规则本地路径}
```

例如分组标识为 `shop`、规则本地路径为 `/api/orders/${id}`，则客户端调用 `http://127.0.0.1:8080/redirect/shop/api/orders/1001`。

- 分组标识限小写字母、数字和中划线（1–40 位），保存时自动校验。
- 删除仍有规则的分组会被拒绝（`409`），需先移动或删除其下规则。
- 管理台「规则」页将分组与规则合二为一：顶部卡片用于创建/编辑/删除分组、按分组筛选与绑定缓存库，下方展示规则列表。

---

### 2. 双请求模型与变量系统

#### 变量语法

| 写法 | 含义 |
| --- | --- |
| `${id}` | 捕获或引用名为 `id` 的变量；变量名规则 `[A-Za-z_][A-Za-z0-9_]*` |
| `${*rest}` | 捕获路径剩余部分（可跨 `/`），仅允许出现在**本服务路径末尾** |
| `\${literal}` 或 `$${literal}` | 输出字面量 `${literal}`，不作为变量解析 |

- **本服务捕获来源**：Path 中的 `${var}` / `${*rest}`、Query / Header / Form 匹配值、JSON Body 模板中的 `${var}`，以及「高级：从 JSON 点路径捕获变量」（`变量名 = a.b.c`）。
- **上游使用位置**：Base URL 之后路径、Path、Query、Header、上游 Body 模板均可自由引用，同一变量可在多处复用。

#### 实时校验与跨方法转换

编辑和保存前均实时校验，默认要求**本服务捕获变量与上游使用变量集合严格相等**：

- 上游使用的每个 `${x}` 必须在本服务侧有且只有一个捕获来源；重复捕获或运行期同名值不一致将被拒绝。
- 本服务捕获但上游未使用的变量默认报错；若仅用于匹配区分，开启「仅匹配变量（`allow_match_only`）」即可降级为警告。
- 支持任意 HTTP 方法及跨方法转发：
  - `GET → POST`：上游 Body 仅由本服务 Path/Query/Header 变量与常量构造。
  - `POST → GET`：本服务 Body 捕获的变量用于上游 Path/Query/Header。
- 匹配与透传细节：
  - Query / Header 未声明字段默认允许通过（可勾选「拒绝未声明的 Query」）；同名 Query / Form 出现多次时取首个值参与匹配与缓存 Key。
  - 上游默认**不透传 Query**、**透传全部 Header**、**不转发原始 Body**，均可在编辑器上游面板按需调整。

---

### 3. 四种运行模式与默认响应

| 模式 | 代码值 | 行为说明 | 响应头 `X-Cache` |
| --- | --- | --- | --- |
| **正常** | `normal` | 优先读缓存，未命中则回源并按策略写入缓存 | `HIT` / `MISS` / `BYPASS` |
| **透传** | `passthrough` | 每次直接回源，不读缓存；成功后刷新缓存源本（保留副本） | `PASSTHROUGH` |
| **拦截** | `intercept` | 只读缓存，绝不访问上游；未命中则返回默认响应 | `HIT` / `FALLBACK` |
| **模拟** | `mock` | 无需上游，按 Mock.js 模板或有状态数据集本地生成响应 | `MOCK` / `HIT` |

**默认响应（Fallback）**可配置状态码、Content-Type、Headers 与 Body，并支持从已有缓存一键载入（自动剔除 `Content-Length`、`Content-Encoding` 等逐跳头）。在以下场景自动触发：

1. 上游连接失败、超时或读取中断；
2. 上游返回 `5xx`（失败响应不会写入缓存）；
3. 拦截模式未命中缓存，或缓存源本状态码 ≥ 500。

> 新建规则默认开启缓存且 `TTL = 0`（永不过期）。WebSocket 请求遵循正常/拦截回放、透传录制三种模式，不经过 HTTP 缓存。

---

### 4. 纯模拟模式与 Mock.js 模板引擎

当规则设为 `mode = "mock"` 时无需配置上游，适合前端独立联调、异常构造与 AI 批量造接口：

- **Mock.js 风格键规则**：
  - 数组重复：`list|10`、`list|5-15`、动态长度 `list|${pageSize|10}`
  - 枚举抽样：`role|1: ["admin", "editor", "viewer"]`
  - 自增/数值/小数/布尔/字符串：`id|+1`、`age|18-60`、`price|10-99.2`、`active|1`、`stars|3`
- **请求变量插值**：支持 `${id}`、默认值 `${q|all}`、类型转换 `${int:page|1}` 等，直接把请求参数回填进响应。
- **30+ 内置占位符**：涵盖中文/英文姓名（`@cname`/`@name`）、邮箱/手机/UUID（`@email`/`@phone`/`@uuid`）、图片与文本（`@image`/`@ctitle`/`@cparagraph`）、时间与轻量日期（`@datetime`、`@iso`、`@iso_now`、`@date_ago(n[, iso|datetime])`、`@date_range`）等。完整清单可通过 `GET /admin/api/ai/schema` 查询。
- **命名场景与条件场景（`conditional_scenarios`）**：
  - 一条规则可定义多个命名场景（如 `default`、`empty`、`unauthorized`、`error_500`），可在规则卡片一键切换，响应头带 `X-Mock-Scenario`。
  - 支持按 Query 缺失/非法或 Header 缺失/存在**自动匹配切换场景**（例如缺少 `Authorization` 自动返回 401），并自动纳入缓存 Key 避免串缓存。
- **按需落盘开关**：开启 `cache_enabled` 时首次生成的响应写入缓存并稳定复现；关闭时每次实时重新生成动态数据。支持配置模拟延迟（`delay_ms`）。

---

### 5. 有状态 CRUD 数据集与关联关系

针对列表页、表单增删改查等需要**数据真实持久化**的场景，内置基于 SQLite 的有状态数据集引擎（`internal/dataset`）：

- **一键 `auto_crud`**：通过 `POST /admin/api/ai/apply` 声明一个数据集并开启 `auto_crud`，自动生成标准 5 条 CRUD 接口（列表 / 详情 / 创建 / 局部更新 / 删除）。
- **开箱即用的查询能力**：
  - 分页：`page` / `pageSize`（支持分页吸附与越界夹取）
  - 精确过滤（白名单字段）、关键字模糊搜索（`search` / `q` / `keyword`）、多方向排序（`-field` / `field:desc` / `order`）
  - 三种响应信封：`data`、`code`、`raw`，以及结构化错误信封 `{"error":{"code","message","fields"}}`
- **声明式数据约束与轻量动作**：
  - `field_rules`：声明式字段校验（类型、长度、枚举、范围、正则等），失败返回 `422` 与字段明细。
  - `required_fields`、`unique_fields` 与组合唯一约束（`unique_constraints`，冲突返回 `409`）。
  - `patch_fields`：PATCH 允许修改的字段白名单。
  - `conventions`：自定义分页、DELETE 状态码、错误码风格、主键前缀与起始值、新建插到最前、每日种子等约定。
  - `derived_fields`：按字段变化自动派生更新其他字段（如 `status=paid` 自动写入 `paid_at`）。
  - `preset` 与 `patch_all`：支持无请求体固定动作（如标记已读/支付/取消）与按 Query 批量更新。
- **规则与数据集关联关系**：
  - 规则通过 `mock_response.dataset.name` 逻辑引用数据集（运行时按「同分组同名 → 未分组全局数据集」解析，同分组同名自动遮蔽全局）。
  - 删除规则不会连带删除数据集；删除仍被规则引用的数据集时返回 `409` 与受影响规则清单，需显式二次确认（`?force=1`）。
  - 管理台提供独立的**「数据集」**（查看配置、种子模板、实时数据、一键重置）与**「关联」**（多对一关系全景、缺失引用一键按规则重建）页面。

---

### 6. 缓存管理、版本副本与 SSE 流式回放

#### 缓存 Key 组成与共享 Token 场景

默认缓存 Key 由 6 部分计算 SHA-256：规则 ID + HTTP 方法 + 全部命中变量 + 最终上游 URL + 请求 Body 哈希（若读取 Body）+ 透传敏感 Header（`Authorization`、`Cookie` 等）。

也可在规则编辑器中自定义 Key 组成（支持 `method`、`url`、`path`、`path_var`、`query`、`header`、`body`、`body_json` 点路径，并可勾选「缺失时绕过缓存」）。

> **典型示例（底图瓦片 / 共享 Token）**：若希望 `?x=1&y=2&z=3&token=A` 与 `token=B` 共享同一缓存，同时回源时仍携带客户端真实 token：
> 1. 本服务 Query 声明 `x=${x}`、`y=${y}`、`z=${z}`、`token=${token}`（或 `exists`）；
> 2. 上游 Query 照常写 `token=${token}`；
> 3. 缓存 Key 组成仅勾选 `method`、`query: x`、`query: y`、`query: z`。

#### 并发去重、响应头与安全过滤

- **Singleflight**：相同 Key 的并发请求只回源一次，首个请求记 `MISS`，等待者记 `HIT`。
- **可观测响应头**：`X-Cache`、`X-Cache-Key`、`X-Cache-Variant`、`X-Mock-Scenario`、`X-Mock-Dataset`、`X-Total-Count`、`X-SSE-Cache`、`X-WS-Groups`。
- **凭据脱敏与安全过滤**：日志与缓存展示自动对 `Authorization`、`Cookie`、`X-Api-Key`、`token`、`sign`、`password` 等打码（Key 哈希仍用原值）；上游返回的 `Set-Cookie` 不会写入缓存且回放时被过滤，防止会话泄露。

#### 缓存编辑、多版本副本、批量清理与按新变量复制

- **直接编辑**：文本/JSON/数值可直接改状态码、Content-Type 与内容（单版本上限 4 MB）；二进制响应支持上传完整文件替换；超过 256 KB 截断文本走文件替换防止丢失。
- **多版本副本**：每条缓存支持创建多个副本（如「正常数据」「空列表」「500 错误」），源本与副本统一拖拽排序，首位生效；生效副本的 `5xx` 会按原样返回，方便前端复现异常；透传模式刷新源本时保留所有副本与排序。
- **占用统计与批量清理**：按规则、HTTP 方法、关键词筛选时实时统计匹配占用（源本 + 全部副本）；支持按 Key 的包含/前缀/后缀/精确匹配先 `dry_run` 预览条数与释放空间，再确认级联删除。
- **按新变量复制**：在缓存详情修改命中变量，后端按规则重建请求并计算新 Key，将当前生效版本（含 SSE 间隔）快速复制到新 Key。

#### SSE 流式录制与回放

上游返回 `Content-Type: text/event-stream` 时自动启用流式处理：

- 首次请求边转发边逐事件录制，结束后合并为一条缓存条目（客户端提前断开时若已开启缓存，服务端会继续在后台读完上游落盘）。
- 回放模式支持 `burst`（立即全量推送）与 `interval`（按原录制间隔还原打字机/推送节奏），响应头带 `X-SSE-Cache: RECORD / REPLAY`。
- 缓存详情支持**逐事件编辑**：修改 `event` / `data` 文本、插入/删除事件、拖拽排序并单独设置每条事件的延迟毫秒数（单版本上限 2 MB）。

---

### 7. WebSocket 录制与回放

WebSocket 握手（`Upgrade: websocket`）复用同一套规则匹配与 `/redirect/{group}{path}` 入口，基于内置 RFC 6455 实现（`internal/wsproto`）：

- **一键标记与零门槛录制**：点击规则卡片上的 **WebSocket** 按钮即可标记为 WS 规则；无对话组时自动切为透传模式，连接一次真实上游即按「客户端消息 → 紧随其后的服务端帧」自动分组录制（含握手后开场主动推送 `unsolicited`），断开后保存；随后切回正常或拦截模式即可稳定本地回放。
- **丰富的对话组配置**：
  - 入站匹配方式：`exact`、`contains`、`regex`、`json`（按点路径取值比较），支持 `text` 与 `binary`（Base64）。
  - 回复帧序列：支持多帧按顺序发送、每帧独立 `delay_ms` 延迟、拖拽排序，以及播完后自动发送 Close 帧（可自定义关闭码）。
  - 开场主动推送：`unsolicited` 帧在握手成功后立即下发。
- **限制与反向代理**：单帧上限 8 MB，不支持压缩扩展；日志中方法记为 `WS`、状态码 `101`。经 Nginx 暴露时请配置升级头与长超时：

```nginx
location /redirect/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
}
```

---

### 8. 任意跨域（CORS）

所有代理入口（除 `/admin` 外）默认开启完整跨域支持：

- 动态回显请求的 `Origin`（不使用 `*`），并下发 `Access-Control-Allow-Credentials: true` 与 `Vary: Origin`，兼容 `credentials: "include"`。
- 浏览器预检（`OPTIONS` + `Access-Control-Request-Method`）直接返回 `204`（缓存 24 小时），不进入规则匹配；自动支持 Chrome 私有网络预检（`Access-Control-Allow-Private-Network: true`）。
- 通过 `Access-Control-Expose-Headers` 暴露 `X-Cache`、`X-Cache-Key`、`X-Cache-Variant`、`X-Mock-Scenario`、`X-Mock-Dataset`、`X-Total-Count`、`X-SSE-Cache`、`X-WS-Groups`、`Content-Length`、`Content-Disposition`。
- 自动覆盖上游/缓存中重复的 `Access-Control-*` 响应头，避免浏览器因重复头拒绝响应。
- 管理端 `/admin` **故意不开启跨域**，保护管理接口不被第三方网页滥用。

---

### 9. 内置测试样例（`/redirect/mock`）

启动时自动幂等写入「内置测试样例」分组（`mock`）与 10 条演示规则，上游由进程内虚拟域名 `builtin.mock` 接管，不占用额外端口且禁止删除（可停用、编辑或复制）：

| 入口路径 | 方法 | 用途与演示特性 |
| --- | --- | --- |
| `/redirect/mock/json` | `GET` | JSON 缓存（TTL 300s），命中后 `nonce` 不变 |
| `/redirect/mock/echo?foo=bar` | `GET` | 回显方法、路径、Query 与脱敏后的请求头 |
| `/redirect/mock/echo` | `POST` | 透传并回显请求体，合法 JSON 额外输出 `body_json` |
| `/redirect/mock/sse` | `GET` | 5 条 SSE 事件（间隔 300ms），首次录制后按间隔回放 |
| `/redirect/mock/status/${code}` | `GET` | 路径变量示例（如 `/404`），仅缓存 200 / 404 |
| `/redirect/mock/delay` | `GET` | 固定延迟 800ms，关闭缓存 |
| `/redirect/mock/binary` | `GET` | 256 字节二进制响应，缓存 600s |
| `/redirect/mock/ws` | `WS` | 欢迎开场帧；发送 `hi` / `hello` 触发预设回复 |
| `/redirect/mock/intercept` | `GET` | 拦截模式示例，只读缓存，未命中返回默认响应 |
| `/redirect/mock/fail` | `GET` | 上游固定 500，演示默认响应（Fallback）兜底 |

---

### 10. AI 接入与 MCP Server

Mock Server 为 AI 编码代理设计了完整的**文档 + 提示词 + 声明式 API + MCP 工具**闭环：

```mermaid
sequenceDiagram
    participant User as 开发者
    participant AI as AI 代理（Claude / Cursor / Codex）
    participant MS as Mock Server

    User->>AI: 粘贴「AI 提示词」页生成的提示词（或挂载 MCP）
    AI->>MS: 读取 /admin/ai.md 或调用 mock_get_schema
    AI->>MS: 查询已有分组与规则（避免重复创建）
    AI->>MS: POST /admin/api/ai/apply 或 mock_apply（幂等建分组 + 数据集 + 规则）
    AI->>MS: 真实请求 /redirect/{group}/... 验证响应与 X-Cache
    MS-->>AI: 返回实测响应与日志
    AI-->>User: 汇报可用接口清单与测试结果
```

#### 方式 A：提示词 + `/admin/ai.md`（零配置）

服务运行后直接提供 **`http://127.0.0.1:8080/admin/ai.md`**。推荐在管理台顶部进入**「AI 提示词」**页：

- 内置 7 套模板：**自动识别项目并补全接口（默认）**、有状态 CRUD、仪表盘统计、登录/鉴权、分页筛选、状态派生动作、批量操作。
- 只需填写分组名称（必填）与可选参数，即可一键复制完整提示词交给任意 AI 工具。

#### 方式 B：原生 MCP Server（推荐给 Claude Code / Cursor / Codex）

零外部依赖 JSON-RPC 2.0 实现，支持两种接入模式：

- **Streamable HTTP**：`POST http://127.0.0.1:8080/admin/mcp`（受 `-admin-token` 保护；`GET /admin/mcp` 返回服务与工具元信息）。
- **stdio 模式**：命令行启动 `bin\mock_server.exe -mcp -db data\system.db`，可直接配置到支持 stdio MCP 的客户端。

内置 **8 个 MCP 工具**：

| 工具名 | 说明 |
| --- | --- |
| `mock_get_schema` | 获取模板语法、全部内置占位符、数据集规范与 `apply` 示例 |
| `mock_apply` | 声明式幂等创建/更新分组、有状态 CRUD 数据集与多条模拟规则 |
| `mock_preview` | 实时预览模板或已有模拟规则的渲染输出 |
| `mock_list_rules` | 查询分组与规则清单 |
| `mock_switch_scenario` | 一键切换指定模拟规则的当前激活场景 |
| `mock_dataset_inspect` | 查看有状态数据集元信息与当前记录 |
| `mock_dataset_reset` | 一键将数据集重置为初始种子数据 |
| `mock_recent_logs` | 查询最近请求日志用于自动排障 |

> **能力边界**：服务聚焦于轻量无状态模拟与被动数据持久化，不实现真实登录会话/权限/Token 吊销、跨表事务与业务勾稽、SQL/JOIN 聚合分析引擎或复杂状态机。替代方案详见 `web/ai.md`。

---

### 11. 多 SQLite 存储、在线迁移与导入导出

#### 多 SQLite 分离架构与安全迁移

- **系统库与缓存库分离**：系统库（默认 `data\system.db`）存储分组、规则、数据集、日志与设置；缓存库（默认 `data\cache.db`）存储缓存条目与副本。
- **任意路径扩库与分组绑定**：可在「设置」页指定任意磁盘路径新建缓存库并按分组绑定，大体积缓存可放到独立磁盘。「默认缓存库」仅决定以后新建分组的默认归属，切换不会静默改动已有分组。
- **四阶段在线迁移与中断恢复**：分组改绑缓存库前先预览条目数与体积，执行 **复制 → 校验 → 切绑 → 清理**；校验失败绝不删源数据。迁移意图写入 `settings`，若进程意外中断，重启后在「设置」页点击「恢复迁移」即可幂等续跑。迁移期间该实例缓存写入受门锁保护（代理请求仍正常回源），管理端冲突操作返回 `409`。
- **WAL 与安全备份**：所有库启用 WAL 模式（`busy_timeout=5000`）。停机后直接复制 `.db` 最稳妥；运行中备份必须同时复制 `.db`、`-wal`、`-shm`，或先在「设置」页点击**「合并 WAL（备份前）」**（`POST /admin/api/maintenance/checkpoint`）。

#### `redirect.pack` 导出与导入

在「规则」页顶部支持一键导出/导入：

- **导出**：按分组树勾选分组与规则，连同对应缓存与副本一并打包为单个 `redirect.pack`（JSON）。
- **导入**：上传 `redirect.pack`，后端按分组 `slug` 与规则自然键幂等去重更新，重复导入不会产生脏数据。

---

### 12. 管理界面全景

支持经反向代理子路径访问（保留 `/admin/` 前缀与末尾斜杠即可，内部资源与 API 全部采用相对路径）：

| 页面 | 路由 | 核心能力 |
| --- | --- | --- |
| **概览** | `#/overview` | 监听地址、服务状态、命中率圆环、缓存占用、最近请求与异常关注 |
| **AI 提示词** | `#/prompts` | 7 套场景模板实时生成提示词，一键复制交给 AI 代理 |
| **调试台** | `#/console` | 方法选择、模板填参（路径/Query/Headers/Body）、响应快照历史、复制 cURL、一键建规则 |
| **规则** | `#/rules` | 分组管理 + 规则列表、模式快切、WS 标记、场景切换、新建模板、规则复制与 `redirect.pack` 导入导出 |
| **规则编辑器** | `#/rules/:id` | 双请求构建器、URL/Headers/cURL 快速写入、`${` 补全、变量联动高亮、SSE/WS/Mock 面板、实时校验与预览 |
| **数据集** | `#/datasets` | 查看所有有状态数据集、高级配置、种子模板、当前数据记录、一键重置与带引用保护的删除 |
| **关联** | `#/relations` | 规则 ↔ 数据集多对一视图、统计与筛选、缺失数据集引用一键按规则重建 |
| **缓存** | `#/cache` | 分组/规则/方法/关键词筛选、实时占用统计、按 Key 批量清理、内容/二进制/SSE 编辑、多版本副本排序、按新变量复制 |
| **日志** | `#/logs` | 8 类缓存状态统计、筛选分页、自动刷新、一键重放、直达缓存与规则 |
| **设置** | `#/settings` | 监听地址/体积上限/超时/令牌配置、多 SQLite 库管理、分组绑库迁移、恢复迁移与合并 WAL |
| **帮助** | `#/help` | 内置完整文档、10 条内置样例说明与 AI 接入快捷入口 |

---

## 命令行参数与端口配置

```text
-addr              监听地址 host:port（默认 127.0.0.1:8080）
-db                系统 SQLite 文件路径（默认 data\system.db；旧单库自动拆分默认缓存库）
-max-body          单次请求/响应体上限，MB（默认 32）
-upstream-timeout  上游超时（默认 30s，如 30s、2m；SSE 流不受整体超时限制）
-admin-token       管理端令牌（默认读环境变量 MOCK_ADMIN_TOKEN；保护 /admin/api/* 与 /admin/mcp）
-mcp               以 MCP stdio 模式启动（通过 stdin/stdout 提供 JSON-RPC 2.0 工具，不启动 HTTP 监听）
-h, --help         显示完整帮助信息并退出
```

修改端口示例：

```bat
bin\mock_server.exe -addr 127.0.0.1:9000    :: 仅本机监听 9000
bin\mock_server.exe -addr 0.0.0.0:9000      :: 局域网监听 9000（建议配合 MOCK_ADMIN_TOKEN）
```

---

## 管理 REST API 速查

全部管理接口挂载在 `/admin/api` 下：

<details>
<summary><b>展开查看完整 REST API 清单（分组 / 规则 / 缓存 / 版本 / 日志 / 数据集 / AI / 多库 / 导入导出）</b></summary>

```text
# 分组与缓存库迁移
GET    /admin/api/groups                                  列出分组（含规则数与绑定缓存库）
POST   /admin/api/groups                                  新建分组 {name, slug, description, cache_db_id}
PUT    /admin/api/groups/{id}                             更新分组
DELETE /admin/api/groups/{id}                             删除分组（有规则时返回 409）
GET    /admin/api/groups/{id}/cache-preview?target_db_id= 预览分组缓存占用（条目数/字节，含副本）
POST   /admin/api/groups/{id}/migrate-db                  整组迁移缓存到目标库并改绑 {"target_db_id":"..."}

# 规则管理
GET    /admin/api/rules                                   列出规则（含分组、模式、校验状态、变量与缓存统计）
POST   /admin/api/rules                                   新建规则（必填 group_id 或 group_slug）
PUT    /admin/api/rules/{id}                              更新规则
DELETE /admin/api/rules/{id}                              删除规则（级联删缓存与副本；内置样例返回 400）
POST   /admin/api/rules/{id}/duplicate                    复制规则（可选覆盖 name / upstream_url，不复制缓存）
POST   /admin/api/rules/validate                          校验规则，返回变量映射、示例请求与上游预览

# 缓存条目、SSE 与版本副本
GET    /admin/api/entries?rule_id=&method=&q=&limit=&offset=  缓存列表（含匹配总占用 bytes）
POST   /admin/api/entries/batch-delete                    按规则/方法/关键词/Key 批量删除（支持 dry_run）
GET    /admin/api/entries/{hash}                          缓存详情（变量、请求/响应快照）
GET    /admin/api/entries/{hash}/body                     原始响应体（源本）
PUT    /admin/api/entries/{hash}                          修改源本内容（status/content_type/body/body_base64/blocks+delays）
PUT    /admin/api/entries/{hash}/sse                      覆盖 SSE 事件块与回放间隔
POST   /admin/api/entries/{hash}/copy                     按新命中变量复制缓存 {"vars":{"id":"2"}}
DELETE /admin/api/entries/{hash}                          删除单条缓存（含全部副本）
POST   /admin/api/flush                                   清空全部或指定规则缓存 {"rule_id":""}
GET    /admin/api/entries/{hash}/variants                 版本列表（源本 + 副本 + active_id）
POST   /admin/api/entries/{hash}/variants                 新建副本 {"from":"original|vid","name":"..."}
GET    /admin/api/entries/{hash}/variants/{vid}           副本详情
PUT    /admin/api/entries/{hash}/variants/{vid}           修改副本（支持 name）
DELETE /admin/api/entries/{hash}/variants/{vid}           删除副本
POST   /admin/api/entries/{hash}/variants/reorder         版本排序 {"ids":[...]}，首位生效

# 日志与统计
GET    /admin/api/logs?limit=20&offset=0&q=&method=&cache= 分页请求日志 {total, items, counts}
DELETE /admin/api/logs                                    清空日志
GET    /admin/api/stats                                   统计信息（条目、体积、各状态次数与命中率）

# AI 声明式接口、有状态数据集与 MCP
GET    /admin/api/ai/schema                               AI 接口规范、模板语法、占位符清单与能力边界
POST   /admin/api/ai/preview                              实时预览模板或模拟规则渲染结果
POST   /admin/api/ai/apply                                声明式幂等创建/更新分组、数据集与多条模拟规则
GET    /admin/api/datasets                                列出数据集（可按 group_id / group_slug 筛选）
POST   /admin/api/datasets                                创建并按 seed_template 初始化数据集
GET    /admin/api/datasets/{id}                           查看数据集元信息与当前记录
DELETE /admin/api/datasets/{id}                           删除数据集（仍被引用返回 409，加 ?force=1 强制删除）
POST   /admin/api/datasets/{id}/reset                     一键重置回初始种子数据
POST   /admin/mcp                                         MCP Streamable HTTP（JSON-RPC 2.0）；GET 返回元信息

# 运行配置、多 SQLite 维护与导入导出
GET    /admin/api/config                                  读取运行配置
PUT    /admin/api/config                                  保存运行配置（addr 重启生效；上限与超时立即生效）
POST   /admin/api/config/clear-token                      清除管理令牌
GET    /admin/api/sqlite-dbs                              已登记 SQLite 文件与占用统计
POST   /admin/api/sqlite-dbs                              新建缓存库 {"name":"...","path":"任意磁盘路径.db"}
DELETE /admin/api/sqlite-dbs/{id}                         删除缓存库登记（不删物理文件）
GET    /admin/api/sqlite-dbs/{id}/default-preview         切换默认库影响预览
POST   /admin/api/sqlite-dbs/{id}/set-default             设为默认缓存库 {"confirm":true}
GET    /admin/api/migrations                              查询未完成迁移状态
POST   /admin/api/migrations/resume                       幂等恢复未完成迁移
POST   /admin/api/maintenance/checkpoint                  合并各库 WAL 回主文件（备份前调用）
POST   /admin/api/export                                  导出 redirect.pack（含规则、缓存与副本）
POST   /admin/api/import                                  导入 redirect.pack（幂等去重更新）
```

</details>

<details>
<summary><b>展开查看双请求规则 JSON 示例（Path 变量 → 上游 Header，GET → POST）</b></summary>

```json
{
  "name": "示例A Path到Header",
  "enabled": true,
  "priority": 10,
  "spec_version": 2,
  "group_slug": "demo",
  "mode": "normal",
  "sse_replay": "burst",
  "fallback": {
    "enabled": false,
    "status": 200,
    "content_type": "application/json",
    "headers": {},
    "body": "{\"ok\":false}"
  },
  "mock": {
    "method": "GET",
    "path": "/api/items/${id}",
    "query": [],
    "headers": [],
    "body": { "mode": "none" },
    "strict_query": false
  },
  "upstream": {
    "method": "POST",
    "base_url": "http://127.0.0.1:3000",
    "path": "/v1/items",
    "query": [],
    "headers": [{ "name": "X-Id", "value": "${id}" }],
    "body": { "mode": "none" },
    "pass_query": false,
    "header_mode": "all"
  },
  "examples": { "id": "42" },
  "cache_enabled": true,
  "cache_ttl": 120,
  "cache_status": [],
  "key_parts": [],
  "allow_match_only": false
}
```

</details>

---

## 项目结构与技术栈

- **技术栈**：Go 1.26 标准库 + `modernc.org/sqlite`（纯 Go SQLite，无 CGO）+ Vue 3（本地内置，无前端构建链）。

```text
mock_server/
├── main.go                       启动入口、命令行参数、路由装配、优雅退出与定时清理
├── main_test.go                  启动与配置优先级测试
├── build-start.bat               根目录快捷脚本：编译并重启（转发至 scripts\restart.bat）
├── internal/                     核心业务包（按职责拆分，均含单元测试）
│   ├── rule/                     双请求规则模型、路径/模板编译、变量映射、条件场景与缓存 Key
│   ├── proxy/                    缓存代理核心：singleflight、转发、纯模拟、SSE/WS 录制回放、CORS
│   ├── mockgen/                  Mock.js 风格模板引擎、变量插值与 30+ 内置占位符
│   ├── dataset/                  有状态 CRUD 数据集引擎（分页/过滤/排序/校验/派生字段/约定）
│   ├── store/                    多 SQLite 持久化（系统库 + 多缓存库 + 四阶段在线迁移 + 导入导出）
│   ├── mcp/                      MCP JSON-RPC 2.0 服务端（Streamable HTTP & stdio）
│   ├── wsproto/                  RFC 6455 WebSocket 握手与帧编解码
│   ├── builtin/                  进程内虚拟上游 builtin.mock 与 10 条内置样例
│   └── admin/                    管理 REST API、声明式 AI 接口、鉴权与静态页面挂载
├── cmd/demo-upstream/            本地演示上游服务（go run ./cmd/demo-upstream）
├── web/                          Vue 3 管理界面（//go:embed web 编译期嵌入）
│   ├── index.html  style.css  vue.global.prod.js  ai.md
│   └── js/                       main.js / store.js / api.js / ui.js / utils.js / icons.js
│       └── views/                概览 / AI 提示词 / 调试台 / 规则 / 规则编辑器 / 数据集 / 关联 / 缓存 / 日志 / 设置 / 帮助
├── scripts/                      Windows 一键脚本（build / start / start-lan / restart / stop-mock.ps1）
├── docs/                         文档、完整截图集（screenshots/）、历史报告（reports/）
├── .github/workflows/ci.yml      CI：gofmt / go vet / go test / go build
├── .gitignore / .gitattributes   忽略运行产物与行尾规范
├── AGENTS.md / AGENT_LOG.md      AI 代理协作规范与逐轮改动记录
└── bin/  data/  logs/            运行与构建产物（已由 .gitignore 排除，不入库）
```

---

## 文档索引与注意事项

### 文档索引

| 文档 | 内容 |
| --- | --- |
| [README.en.md](README.en.md) | 英文版项目说明（English README） |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 贡献指南：开发环境、提交前检查与 PR 流程 |
| [SECURITY.md](SECURITY.md) | 安全策略与漏洞私密报告方式 |
| [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) | 社区行为准则（Contributor Covenant 2.1） |
| [CHANGELOG.md](CHANGELOG.md) | 版本变更记录（Keep a Changelog） |
| [web/ai.md](web/ai.md)（运行期：`/admin/ai.md`） | 面向 AI 代理的完整接口指南：规则 JSON、数据集高级配置、条件场景、轻量日期与能力边界 |
| [docs/SCREENSHOTS.md](docs/SCREENSHOTS.md) | 管理界面完整 16 张截图集与重新生成方法 |
| [AGENT_LOG.md](AGENT_LOG.md) | 逐轮改动记录（目标、文件清单、验证结果与遗留项） |
| [docs/reports/README.md](docs/reports/README.md) | 历史项目分析、接口验收报告与测试脚本 |
| [AGENTS.md](AGENTS.md) | 项目编码与代理协作约定 |

### 注意事项

- `/admin` 前缀被管理端保留，规则本地路径不可使用 `/admin` 开头。
- 请求日志自动保留最近 1000 条并定期修剪；过期缓存由后台每 10 分钟清理一次（启动时亦执行一次）。
- 缓存与日志展示会自动对常见鉴权头与凭据 Query 参数打码，但响应体与路径仍按明文落盘 SQLite，请勿用于敏感生产数据。
- 修改 `web/` 前端文件后，必须重新执行 `go build`（或双击 `build-start.bat`）才会嵌入新二进制。

---

## 许可证

本项目基于 [MIT License](LICENSE) 开源，Copyright (c) 2026 SunIBAS。欢迎提交 Issue 与 Pull Request，参与方式见 [CONTRIBUTING.md](CONTRIBUTING.md)。
