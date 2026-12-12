# Mock Server — 双请求模型的可配置缓存代理

用 Go 编写的本地缓存代理。每条规则同时描述两件事：

- **本服务请求**：用户如何调用、如何匹配（方法、Path、Query、Headers、Body）
- **上游请求**：命中后如何转发（方法、Base URL、Path、Query、Headers、Body）

两侧通过 `${变量名}` 关联：本服务侧负责**捕获**，上游侧负责**使用**。变量按名称对齐，不按出现顺序，因此可以把 Path 变量搬到上游 Header，或把 Body 字段搬到上游 Query。

- 规则支持任意 HTTP 方法，本服务方法与上游方法可以不同（如 `GET → POST`）
- **分组隔离入口**：规则必须归属分组，对外统一为 `/redirect/{分组标识}/{规则路径}`
- **三种运行模式**：正常（缓存 + 回源）、透传（每次回源并记录最新响应）、拦截（只读缓存，未命中返回默认响应）
- **任意跨域**：代理入口回显任意 Origin，允许任意方法与请求头、允许携带凭据，并自动处理预检请求
- **缓存可直接编辑**：文本 / JSON / 数值响应改内容，二进制整体替换文件；还可创建多个副本并按优先级排序，指定正常 / 拦截模式默认回放哪个版本（源本也参与排序）
- **一键复制**：规则列表可复制整条规则；缓存详情可「按新变量复制」，修改命中变量后生成一条新 Key、响应内容相同的缓存条目
- **WebSocket 一键标记**：规则卡片上的 WebSocket 按钮会自动切换透传、录制真实对话并清楚显示组数，无需理解模式与对话组的组合
- **内置测试样例**：启动时幂等写入 `/redirect/mock` 分组与 10 条演示规则（JSON 缓存、回显、SSE、状态码、慢响应、二进制、WebSocket、拦截与兜底），不允许删除
- **帮助中心**：管理界面内置完整使用说明与全部内置接口的调用示例、返回说明和 cURL
- **类 Postman 控制台**：参数/Headers/Body 编辑、历史记录（含响应快照回填）、响应详情、缓存 Key 跳转、一键生成试用请求
- 规则编辑器：双请求构建器 + 变量映射表 + `${` 自动补全 + 两侧字段高亮 + 实时校验
- 数据存储 **SQLite**（纯 Go 驱动，无 CGO），规则、缓存、请求日志落盘
- 管理界面为 **Vue 3**（内嵌进二进制，无需 Node/构建，离线可用）

## 界面预览

启动后访问 `http://127.0.0.1:8080/admin/`。界面已内嵌进二进制，不需要 Node 或单独的静态服务器。

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/overview.png" alt="概览页"></td>
    <td width="50%"><img src="docs/screenshots/console.png" alt="调试台"></td>
  </tr>
  <tr>
    <td align="center"><sub>概览：监听地址、命中率、缓存体积与最近请求</sub></td>
    <td align="center"><sub>调试台：发请求、看响应、复制 cURL、保存为规则</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/rules.png" alt="规则页"></td>
    <td width="50%"><img src="docs/screenshots/rule-editor.png" alt="规则编辑器"></td>
  </tr>
  <tr>
    <td align="center"><sub>规则：分组、入口、模式与缓存状态一览</sub></td>
    <td align="center"><sub>规则编辑器：双请求构建器、变量映射与实时校验</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/cache.png" alt="缓存页"></td>
    <td width="50%"><img src="docs/screenshots/logs.png" alt="日志页"></td>
  </tr>
  <tr>
    <td align="center"><sub>缓存：Key 组成、命中变量与响应版本</sub></td>
    <td align="center"><sub>日志：HIT / MISS / BYPASS / PASS 分类与筛选</sub></td>
  </tr>
</table>

更多截图（缓存详情、新建规则模板、编辑器下半部分、帮助页、移动端）见 [docs/SCREENSHOTS.md](docs/SCREENSHOTS.md)。截图取自全新数据库（含内置测试样例），演示数据不是真实业务数据。

## 快速开始

```bat
:: 方式一：双击 start.bat（直接运行现有 exe）
:: 方式二：双击 restart.bat（重新编译后再启动；只结束本目录的 mock_server.exe，不影响 8080 上的其它程序）
:: 方式三：命令行
mock_server.exe
```

默认监听 `127.0.0.1:8080`（仅本机，不会触发 Windows 防火墙授权弹窗）。

- 管理界面：<http://127.0.0.1:8080/admin/>
- 局域网访问：`start-lan.bat`，或 `mock_server.exe -addr 0.0.0.0:8080`（首次会弹防火墙授权）
- 查看全部参数：`mock_server.exe -h` 或 `mock_server.exe --help`

> 三个脚本的端口一致（8080）：`start.bat` 与 `restart.bat` 都是 `127.0.0.1:8080`，`start-lan.bat` 是 `0.0.0.0:8080`。端口按脚本里的 `-addr` 为准，可自行修改。

### 局域网共享必须先设令牌

`/admin/api/*` 默认没有鉴权，任何人只要能访问端口就能改规则、读缓存与日志。允许局域网访问时请设置管理令牌：

```bat
set MOCK_ADMIN_TOKEN=换成你自己的口令
start-lan.bat
```

设置后管理接口需要 `Authorization: Bearer <token>`（也接受 `X-Admin-Token` 头或 Cookie）。浏览器第一次打开界面会弹窗要求输入令牌并记住；不设置则保持原来的零门槛本机开发体验。也可以改用 `-admin-token` 参数，作用相同。

`/admin/api/*` 的写操作（POST / PUT / DELETE）只接受同源请求：浏览器带来的 `Origin` 与当前 `Host`（或反向代理的 `X-Forwarded-Host`）不一致，或带 `Sec-Fetch-Site: cross-site` 时返回 403。这样别的网站无法借浏览器（含 Cookie 里的令牌）清空缓存或改规则；curl 与脚本不带 `Origin`，照常可用。

### 构建与打包

```bat
go build -o mock_server.exe .
```

管理界面位于 `web/`，通过 `main.go` 中的 `//go:embed web` 在**编译时**嵌入二进制。`go build` 产物就是单文件 exe，运行时不需要 `web/` 目录，也不需要 Node/npm。修改前端文件后必须重新编译才会生效（`restart.bat` 会自动重新编译）。

首次启动会创建 `mock_server.db`，自动创建「示例分组」（标识 `demo`）并写入一条示例规则，入口为 `/redirect/demo/api/3000/{a}/{b}/{c}`；同时创建「内置测试样例」分组（标识 `mock`），写入 10 条演示规则，入口为 `/redirect/mock/...`。内置样例标记为「内置」、不允许删除，可停用或修改参数。完整调用说明见管理界面「帮助」页。旧版 `{变量}` 规则会在读取时自动转换为新模型，并归入「默认分组」；无法转换的规则会在管理界面标记并给出原因。

### 用演示上游验证

```bash
go run ./cmd/demo-upstream
```

```bash
curl -i http://127.0.0.1:8080/redirect/demo/api/3000/0/0/1     # X-Cache: MISS（回源并写缓存）
curl -i http://127.0.0.1:8080/redirect/demo/api/3000/0/0/1     # X-Cache: HIT（直接返回缓存）
```

也可以直接在管理界面「调试台」发请求，查看 `X-Cache`、耗时、响应头与响应体。

## 分组与规则入口

所有规则都必须归属一个分组，客户端实际请求的路径统一为：

```
/redirect/{分组标识}{规则本地路径}
```

例如先建分组 `chongqing`，再建本地路径为 `/api/user/${id}` 的规则，最终调用 `http://127.0.0.1:8080/redirect/chongqing/api/user/42`。

- 分组标识限小写字母、数字和中划线（1–40 位），保存时自动校验
- 新建规则前必须先选分组；未选择分组无法保存，规则列表会引导先创建分组
- 删除仍有规则的分组会被拒绝（409），需要先移动或删除规则
- 管理界面的「规则」页合并了分组与规则：顶部卡片可新建、编辑、删除分组并按分组筛选，下方列表展示该分组下的规则

## 内置测试样例（`/redirect/mock`）

服务启动时会幂等写入分组「内置测试样例」（标识 `mock`）与 10 条演示规则。上游统一使用虚拟域名 `builtin.mock`，在进程内被接管，无需额外进程，也不占用端口。

| 入口 | 方法 | 说明 |
| --- | --- | --- |
| `/redirect/mock/json` | GET | JSON 缓存，TTL 300 秒，命中后 `nonce` 不变 |
| `/redirect/mock/echo?foo=bar` | GET | 回显方法、路径、Query 与请求头（敏感头打码） |
| `/redirect/mock/echo` | POST | 透传并回显请求体，合法 JSON 额外返回 `body_json` |
| `/redirect/mock/sse` | GET | 5 条 SSE 事件，间隔 300ms；首次录制，之后按原间隔回放 |
| `/redirect/mock/status/404` | GET | 路径变量 `${code}`，仅缓存 200/404 |
| `/redirect/mock/delay` | GET | 上游固定等待 800ms，不缓存 |
| `/redirect/mock/binary` | GET | 256 字节二进制，缓存 600 秒 |
| `/redirect/mock/ws` | WebSocket | 开场欢迎帧；发送 `hi` / `hello` 触发两组预设回复 |
| `/redirect/mock/intercept` | GET | 拦截模式，只读缓存，未命中返回默认响应 |
| `/redirect/mock/fail` | GET | 上游固定 500，返回失败默认响应 |

内置样例在 API 与界面两层都禁止删除；可以停用、修改参数，也可以复制为自己的规则。更完整的调用方式、示例响应与规则配置说明见管理界面「帮助」页（`http://127.0.0.1:8080/admin/#/help`）。

## 运行模式与默认响应

每条规则可选择一种运行模式：

| 模式 | 行为 | `X-Cache` |
| --- | --- | --- |
| 正常 `normal` | 回源，按缓存策略读写；未命中时回源并写缓存 | `HIT` / `MISS` / `BYPASS` |
| 透传 `passthrough` | 每次都回源，不读缓存；成功后把最新响应写入缓存备用 | `PASSTHROUGH` |
| 拦截 `intercept` | 只读缓存，绝不回源；未命中时返回默认响应 | `HIT` / `FALLBACK` |

「默认响应」可配置状态码、Content-Type、响应头和响应体，并支持从已有缓存条目一键载入（自动剔除 `Content-Length`、`Content-Encoding` 等逐跳头）。三种模式都适用：

- 上游连接失败、超时或读取失败
- 上游返回 5xx（失败响应不会写入缓存）
- 拦截模式未命中缓存，或缓存本身的响应码 ≥ 500

返回给调用方的状态码、Headers 与 Body 全部使用默认响应中的配置，例如上游 500 而默认响应配置为 200，则客户端收到 200。拦截模式未配置默认响应时仍可保存，但未命中缓存会返回 502。新建规则默认**开启缓存且 TTL 为 0（永不过期）**；可在规则编辑器中关闭或改成具体秒数（拦截未开缓存会触发警告）。新建规则需先填写规则名称并选择分组，才会进入编辑器。

WebSocket 请求同样遵循三种模式：正常与拦截回放本地对话组，透传则连接上游并录制；不经过 HTTP 缓存。详见 [WebSocket](#websocket)。

## 变量语法

| 写法 | 含义 |
| --- | --- |
| `${id}` | 捕获或使用名为 `id` 的变量；变量名限 `[A-Za-z_][A-Za-z0-9_]*` |
| `${*rest}` | 捕获路径剩余部分（可跨 `/`），只能出现在**本服务路径末尾** |
| `\${literal}` 或 `$${literal}` | 输出字面量 `${literal}`，不当作变量 |

本服务侧的捕获来源：

- Path 中的 `${var}` / `${*rest}`
- Query / Header / 表单字段的匹配值
- JSON Body 模板中的 `${var}`（字符串内或值位置）
- 「高级：从 JSON 点路径捕获变量」中的 `变量名 = 点路径`

上游侧的 Path / Query / Header / Base 之后的路径 / Body 模板都可以使用这些变量。

## 校验规则

保存前和编辑时都会实时校验，默认要求**变量集合严格相等**：

- 上游使用的每个 `${x}` 都必须在本服务侧有且只有一个捕获来源
- 本服务捕获的变量默认必须在上游使用；仅用于区分匹配时，开启「仅匹配变量」即可降级为警告
- 同一变量重复出现在上游多处只算一次使用；静态字段不算变量
- 仅上游存在 = 错误；仅本服务存在 = 错误（除非开启仅匹配）
- 同一变量从两个不同位置捕获（如 Path 和 Header）= 错误；运行期若同名变量值不一致也会拒绝匹配
- 本服务或上游为 GET/HEAD 时不能配置 Body；上游 Body 只能是构造式，不能透传
- 非法 JSON、非法 URL、非法 Header 名、非末尾的 `${*rest}`、非法变量名都会报错
- 上游为 `GET/HEAD` 而本服务有 Body、或本服务为 `GET/HEAD` 而上游构造 Body 时，会给出方法转换提示

变量映射表会显示每个变量的「本服务来源 / 上游使用 / 示例值 / 状态」，顶部汇总 `N 个变量，M 个已映射，K 个错误`；存在错误时点击保存会提示首个错误并保留当前编辑内容。

## 请求匹配与转发

- **Path**：静态段精确匹配，`${var}` 捕获单段，`${*rest}` 捕获剩余路径
- **Query / Header**：声明了名称和值的字段参与匹配；`匹配值` 可以是固定值或模板
- **Body**：`json` 模式按模板结构匹配（可选严格拒绝额外字段），`text` 模式支持模板，`form` 模式按字段匹配；`无` 表示不检查
- 未声明的 Query / Header 默认允许出现（可在本服务侧开启「拒绝未声明的 Query」）
- 同名 Query / 表单字段出现多次时只匹配、只参与缓存 Key 的第一个值（`?a=1&a=2` 只看 `a=1`）
- 上游默认行为：**不通传 Query**、**透传全部 Header**、**不转发原始 Body**；可在上游请求面板中调整

方法可以不同。例如 `GET → POST` 时，上游 Body 只能由本服务 Path/Query/Header 中的变量和常量构造，无法读取客户端 Body；`POST → GET` 时，本服务 Body 中的变量必须在上游 Path/Query/Header 中使用。

## 跨域（CORS）

代理入口（`/` 下除 `/admin` 外的所有路径）默认开启任意跨域：

- 回显请求的 `Origin`，并返回 `Access-Control-Allow-Origin`（不使用 `*`，因此允许 `credentials: "include"`）；同时返回 `Access-Control-Allow-Credentials: true`
- 浏览器预检（`OPTIONS` + `Access-Control-Request-Method`）由服务直接返回 `204`，不会进入规则匹配，也不会访问上游；`Access-Control-Allow-Methods` 包含常用方法并回显自定义方法，`Access-Control-Allow-Headers` 原样回显请求头，预检结果缓存 24 小时
- Chrome 私有网络预检（`Access-Control-Request-Private-Network`）会得到 `Access-Control-Allow-Private-Network: true`
- 代理响应可通过 `Access-Control-Expose-Headers` 读取 `X-Cache`、`X-Cache-Key`、`X-Cache-Variant`、`X-SSE-Cache`、`X-WS-Groups`、`Content-Length`、`Content-Disposition`
- 普通响应带 `Vary: Origin`，避免中间缓存把某个 Origin 的响应复用到其他 Origin
- 上游、默认响应或缓存条目中自带的 `Access-Control-*` 头会在写出时被忽略并替换为上述值，避免出现重复的 `Access-Control-Allow-Origin` 导致浏览器拒绝
- 不带 `Origin` 的请求不受影响；带 `Origin` 但缺少 `Access-Control-Request-Method` 的普通 `OPTIONS` 仍按规则处理，可用于显式模拟预检
- 管理端 `/admin` **不开启**跨域：管理接口默认没有鉴权，若对任意网站开放，任何页面都能读取和修改规则、缓存与日志。管理界面与 API 请从同一来源访问（局域网共享时请按上节设置 `MOCK_ADMIN_TOKEN`）

## 缓存

默认缓存 Key 由以下内容组成：

1. 规则 ID（不同规则天然隔离）
2. HTTP 方法
3. 全部变量及其取值
4. 最终上游 URL
5. 请求 Body 哈希（本服务或上游会读取 Body 时）
6. 透传的敏感 Header（`Authorization`、`Cookie` 等）

也可以显式配置 Key 组成（方法、最终 URL、路径、路径变量、Query、Header、Body、Body JSON 点路径），并勾选「缺失时绕过缓存」。使用自定义 Key 且开启了 Header 透传时，如果未包含鉴权 Header，会提示不同凭据可能命中同一缓存。

### 只让部分参数参与匹配与缓存（共享 token 的瓦片服务）

默认 Key 会带上**全部命中变量**和最终上游 URL，所以 `?x=1&y=2&z=3&token=A` 与 `token=B` 是两个 Key。底图瓦片这类场景通常希望「xyz 相同即视为同一张图，token 只影响回源」，做法是把 token 从 Key 里排除：

- 本服务侧 Query：`x=${x}`、`y=${y}`、`z=${z}`、`token=${token}`。`${token}` 是通配捕获，任意 token 都算匹配；只想「必须带 token、取值不限」也可以把该行的匹配方式设为 `exists`。
- 上游侧 Query 照常写 `token=${token}`，回源时带的是**客户端真实的 token**。
- 缓存 Key 组成只填 4 项：`method`、`query: x`、`query: y`、`query: z`。

效果：换 token 仍命中同一条缓存，只有 xyz 变化才回源。管理端「规则编辑器 → 缓存 Key 组成」就是这套配置的图形界面。两点注意：Key 不含 token 后，token 失效也不会自动反映（需要清缓存或配 TTL）；如果上游对不同 token 返回不同内容（水印、署名），不能这样共享。校验会给出「未包含鉴权 Header」的提示，属预期行为。

响应头：

- `X-Cache: MISS / HIT / BYPASS`：正常模式下回源 / 命中缓存 / 绕过缓存（BYPASS 表示规则关闭了缓存，或自定义 Key 的必需项缺失）
- `X-Cache: PASSTHROUGH`：透传模式，本次已回源并刷新缓存
- `X-Cache: FALLBACK`：回源失败、上游 5xx、拦截未命中或缓存本身为 5xx，返回了规则配置的默认响应
- `X-Cache: PASS`：没有规则匹配，直接返回 404（不经过缓存）
- `X-Cache-Key`：本次请求的缓存 Key（SHA-256）
- `X-Cache-Variant`：本次回放使用了副本时，返回副本 ID（使用源本时不返回）
- `X-SSE-Cache: RECORD / REPLAY`：SSE 流的录制 / 缓存回放
- 相同 Key 的并发请求只会回源一次（singleflight），只有一个请求记 `MISS`，其余等待者记 `HIT`；SSE 的并发等待者会等录制完成后整体回放

缓存条目和请求日志会记录本次命中的变量；来自鉴权 Header 的变量值在展示时打码为 `***`，Query 中的凭据类参数（`token`、`api_key`、`sign`、`password` 等）同样打码。在控制台或日志中点击缓存 Key 可直接跳到对应缓存条目。

上游返回的 `Set-Cookie` 不会写进缓存，回放时也会被过滤：把一次请求的会话固化下来、反复发给所有调用方是危险的。需要观察登录态时请用透传模式。

缓存详情底部提供「按新变量复制」：服务按规则用新变量值重建请求并重新计算 Key，把当前生效版本的响应（含 SSE 事件间隔）复制到新 Key。为免生成永远命不中的条目，无法还原原 Key（规则已修改、请求体含模板外字段等）或新 Key 已存在时会直接拒绝；来自鉴权 Header 的变量必须重新填写。

### SSE 流式响应

当上游响应的 `Content-Type` 为 `text/event-stream` 时自动启用流式处理：

- 首次请求边转发边逐事件录制，客户端与上游都结束后把完整事件流（多个 `event` / `data` 块）作为**一条**缓存条目写入
- 客户端提前断开时，如果规则已开启缓存，服务端会在后台继续读完上游并写入缓存（适用于“收到 `done` 就主动断开”的客户端）；上游中途报错、超时或超过体积上限时仍不缓存，避免回放不完整的消息
- 规则未开启缓存（或必需的 Key 组成缺失）时请求固定标记为 `X-Cache: BYPASS`，SSE 也不会录制
- 之后相同 Key 的请求直接回放上一次的完整消息，不再访问上游
- 规则中的「SSE 回放方式」：`burst`（默认，立即按顺序全部推送）或 `interval`（按上次录制的相邻事件间隔推送）
- 响应头 `X-SSE-Cache: RECORD` 表示本次录制，`REPLAY` 表示命中缓存回放
- 正常/拦截模式命中缓存时回放；透传模式仍每次回源并刷新录制。上游客户端不设置整体超时，仅约束响应头到达时间
- 缓存详情识别到 SSE 后可「编辑事件」：逐条修改 `event` / `data` 文本、删除、拖拽或上移/下移排序，或在任意事件后插入新事件；每条事件可单独设置回放前的等待毫秒数。保存会覆盖该缓存条目的内容，之后命中回放的就是修改后的消息
  - 接口：`PUT /admin/api/entries/{hash}/sse`，请求体 `{"blocks": ["event: tick\ndata: 1", ...], "delays": [0, 250, ...]}`；`delays` 与 `blocks` 等长，非 SSE 条目或空事件会被拒绝
  - 遇到 Body 已在详情中截断（超过 256 KB）的条目时会禁用编辑，避免保存后丢失未展示内容

### 缓存内容编辑与版本副本

缓存详情里的每个版本都可以直接修改，保存后立即影响回放：

- **文本 / JSON / 数值**：点「编辑内容」修改状态码、Content-Type 与响应体，按普通文本保存
- **二进制**：点「替换文件」上传完整文件覆盖响应体；二进制内容不允许按文本编辑。超过 256 KB 被截断的文本也走文件替换，避免保存残缺内容
- **SSE**：按事件编辑，规则同上（每个版本独立保存自己的事件流与间隔）
- **单个版本上限**：文本 / 二进制 4 MB，SSE 2 MB；上传文件建议 ≤ 3 MB（Base64 编码会额外占用空间）

「响应版本」面板会把源本与全部副本按优先级从高到低排列：

- 新建副本默认复制当前选中版本的内容，**不会自动生效**，方便先改成错误响应/边界数据
- 点「生效」或拖拽 / ↑↓ 调整顺序；第一位的版本用于正常与拦截模式的缓存回放，源本也参与排序
- 副本可重命名、删除；删除条目或规则时会级联删除其全部副本
- 回放使用副本时响应头带 `X-Cache-Variant: {副本 ID}`；使用源本时不带该头
- 副本是显式选择的返回内容：即使规则配置了「缓存 5xx 返回默认响应」，生效副本的 5xx 也会按原样返回，便于错误重现
- 缓存列表会显示生效版本、副本数量，并按生效副本的状态码与大小展示
- 透传模式仍每次回源并覆盖源本，副本保持不变，优先级排序也保留

对应的管理接口：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `PUT` | `/admin/api/entries/{hash}` | 修改源本：`status` / `content_type` / `body` / `body_base64` / `blocks` + `delays` |
| `GET` | `/admin/api/entries/{hash}/variants` | 版本列表（源本、副本、`active_id`） |
| `POST` | `/admin/api/entries/{hash}/variants` | 新建副本：`{"from":"original" 或副本 ID, "name":"…"}` |
| `GET` | `/admin/api/entries/{hash}/variants/{vid}` | 副本详情（含响应体） |
| `PUT` | `/admin/api/entries/{hash}/variants/{vid}` | 修改副本（字段同源本，另支持 `name`） |
| `DELETE` | `/admin/api/entries/{hash}/variants/{vid}` | 删除副本 |
| `POST` | `/admin/api/entries/{hash}/variants/reorder` | 排序：`{"ids":["副本ID","original", …]}`，首位生效 |
| `POST` | `/admin/api/entries/{hash}/copy` | 按新命中变量复制缓存：`{"vars":{"id":"2"}}`，未提供的变量沿用原值 |

`body` 与 `body_base64` 互斥；SSE 版本用 `blocks` + `delays`，与 `body`/`body_base64` 互斥。

## WebSocket

当请求是 WebSocket 握手（`Upgrade: websocket`）时，按与 HTTP 相同的方式匹配规则（路径、Query、Header 等，握手固定为 `GET`）。入口同样是 `/redirect/{分组标识}{路径}`。

### 一键标记

规则列表每张卡片上都有一个 **WebSocket** 按钮：

- 点击后规则被标记为 WebSocket，编辑器顶部的协议切换也会同步显示。
- 还没有对话组时自动切换为**透传**，并把本服务方法改为 `GET`；连接一次真实上游即可自动录制对话组。
- 录制完成后按钮显示 `WebSocket · N 组`，此时可切回正常/拦截做本地回放；已有对话组时点击按钮会直接进入编辑器。

### 对话组

WebSocket 规则由一组「对话组」构成，每个对话组描述：**收到什么样的客户端消息** → **依次回复哪些帧**。

```json
"ws": {
  "groups": [
    {
      "name": "打招呼",
      "match": "exact",
      "value": "hi",
      "kind": "text",
      "frames": [
        { "kind": "text", "data": "你好，第一条", "delay_ms": 0 },
        { "kind": "text", "data": "第二条", "delay_ms": 120 }
      ],
      "close": false,
      "close_code": 1000
    }
  ],
  "unsolicited": [
    { "kind": "text", "data": "欢迎连接", "delay_ms": 0 }
  ]
}
```

- **匹配方式**：`exact`（默认，完全相同）、`contains`、`regex`、`json`（配合 `path` 点路径取字段再比较）
- **入站类型**：`text` 或 `binary`；二进制消息在配置与录制中都使用 Base64 字符串
- **帧**：按顺序发送，`delay_ms` 是相对上一帧的等待时间；`kind` 同样是 `text` / `binary`
- **重放规则**：同一条消息每次发送都从该组第一帧重新播放，**不保留上下文**；连续发送多条消息时，回复按队列串行发送，不会交叉
- **不支持的组合**：不同消息之间的上下文关联不会被记录或推断。需要不同的对话流程时，请为它们分别建立规则
- **开场主动推送**：`unsolicited` 中的帧在连接建立后立即按顺序发送，不需要客户端先发消息
- **关闭连接**：勾选「播完关闭连接」后发送完该组帧即发送 Close（默认 1000），可用于模拟“一条命令结束会话”
- 未命中任何对话组的消息会被忽略，同时在日志的 `error` 字段记录未匹配条数

### 运行模式

- **正常 / 拦截**：本地回放规则中的对话组，不访问上游；响应头 `X-Cache: HIT`，并带 `X-WS-Groups: {组数}`
- **透传**：先拨通上游（`http→ws`、`https→wss`，并透传客户端子协议），再完成握手，双向转发所有帧；响应头 `X-Cache: PASSTHROUGH`
  - 透传期间会按「客户端消息 → 紧随其后的服务端帧」分组录制；连接结束后**整份覆盖**该规则的 `ws` 配置（包括 `unsolicited`，即握手后立即到达的上游帧）
  - 因此可以先用透传模式连一次真实上游完成录制，再把模式切回正常/拦截，用录下来的对话组做稳定回放
  - 录制只在断开时保存；如果多次连接同一规则，最后一次连接的结果会覆盖之前的内容
- 缓存对 WebSocket 不生效；规则中开启的 HTTP 缓存配置不会影响握手与帧转发

### 限制

- 仅支持 RFC 6455 基础协议：不支持扩展（压缩等）；服务端发送的帧不分片，但接受客户端分片消息
- 单帧上限 8 MB（二进制按解码后计算），超过会断开连接
- 握手失败、上游不可达时：有默认响应则返回该响应的状态码与 Body，否则返回 502
- 日志中 WebSocket 请求的方法记为 `WS`、状态码为 `101`

### 反向代理

经 Nginx 暴露时需要转发升级头，并给足读超时（较长连接）：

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

## 管理界面

管理界面资源与管理 API 均基于当前 `/admin/` 页面使用相对路径，支持经反向代理子路径访问。代理地址需保留 `/admin/` 前缀和末尾斜杠，例如 `https://example.com/proxy/mock/admin/` 应转发到后端 `/admin/`，不要把 `/admin/api` 重写到代理根路径。

- **概览**：监听地址、分组/规则状态、缓存体积、命中率与最近请求，合并为单个顶部卡片
- **调试台**：自定义方法选择器、发请求、看响应、复制 cURL、保存历史、从当前请求创建规则；从规则填充后 URL 以模板只读展示（如 `/redirect/chongqing/layer/${z}/${x}/${y}`），路径变量与查询参数分别在「路径」「参数」表单填写，可一键切换为手动编辑；点击历史记录会同时还原请求模板、路径参数与响应快照（响应体最多保存 48KB）
- **规则**：分组与规则合并在同一页；顶部分组卡片可新建/编辑/删除分组并按分组筛选，下方规则列表展示运行模式、实际入口路径、变量数、校验状态、WebSocket 对话组数量与缓存条目数，列表内可直接切换正常/透传/拦截；新建规则时可先选模板（空白 / JSON 接口缓存 / 带路径变量 / POST + JSON），复制规则时上游地址可留空沿用原值；内置样例标记「内置」并锁定删除
- **缓存**：Key 组成、命中变量、请求/响应快照、单条删除；文本/JSON/数值可直接编辑，二进制可整体替换文件；SSE 支持按事件编辑、插入、删除，版本与 SSE 事件都支持拖拽排序；可创建多个副本并按优先级指定正常/拦截模式的回放版本；规则筛选按分组归类；默认每页 20 条，可切换 20/50/100 并翻页
- **日志**：HIT/MISS/BYPASS/PASS/PASSTHROUGH/FALLBACK 分类统计、搜索与方法/缓存状态筛选、分页（默认 20 条，可切换 50/100）、自动刷新、重放、跳转缓存或规则；WebSocket 请求以 `WS` 方法和 `101` 状态展示
- **帮助**：内置使用说明，覆盖快速开始、核心概念、变量与缓存 Key、缓存/SSE/版本、WebSocket、CORS、常见问题，以及全部内置测试接口的调用方式与返回说明
- **导入 / 导出**：规则页顶部提供导出与导入按钮。导出时按分组树勾选（默认全选分组及其全部规则），同时带上这些规则的缓存与副本，打包为单个 `redirect.pack`（JSON）；导入时选择该文件即可，后端自动解包并按分组 slug、规则自然键去重更新，重复导入不会产生重复数据

规则编辑器中的交互：

- 新建规则顶部有「三步创建一条规则」提示（可关闭），并可直接跳转帮助页；右上角始终有帮助按钮
- 顶部先选分组与运行模式，并实时预览最终入口路径 `/redirect/{分组}{路径}`
- 顶部再选「本服务方法 → 上游方法」
- 新建规则会自动填入名称；若清空名称后保存，页面会提示并聚焦到标题输入框
- 「保存」固定在页面底部工具栏的「取消」之前，滚动到页面任意位置都能直接点击（窄屏下随页面排列）
- 上游请求支持「快速写入」：URL 字符串（自动拆分 Base URL、路径、Query）、Headers JSON、cURL 导入（兼容 Linux `\` 与 Windows `^` 续行；整页复制出多条 curl 时按命令逐条拆分，可下拉选择导入其中一条，识别失败时可手动指定 URL）
- 「SSE 回放方式」可选择立即全部推送或按原事件间隔推送
- 「WebSocket 对话组」区域可添加多组：设置入站类型与匹配方式、编写回复帧（文本 / Base64 二进制、帧间延迟），对话组、组内帧与开场帧均支持拖拽排序（上下按钮保留），可选择播完是否关闭连接；另有「开场主动推送」用于连接后立即下发
- 透传模式下连接一次真实上游即可自动录制对话组；保存前请确认录制结果，因为录制会覆盖手工编辑的内容
- `${` 触发自动补全，可插入已有变量或直接新建
- 点击变量映射表中的一行，会高亮两侧所有使用该变量的字段
- 「预览上游请求」按示例值渲染真实上游请求；「生成试用请求」把示例请求填入调试台
- 「默认响应」可从缓存条目中选择一条载入，自动带出状态码、Content-Type、响应头与响应体

## 命令行参数

运行 `mock_server.exe -h` 或 `mock_server.exe --help` 可查看完整帮助与示例。

```
-addr              监听地址 host:port（默认 127.0.0.1:8080）
-db                SQLite 文件路径（默认 mock_server.db）
-max-body          单次请求/响应体上限，MB（默认 32）
-upstream-timeout  上游超时（默认 30s）：限制等待响应头与读取响应体的总时长，SSE 流不受此限制
-admin-token       管理端令牌；设置后 /admin/api/* 需带 Authorization: Bearer <token>（默认读环境变量 MOCK_ADMIN_TOKEN）
-h, --help         显示帮助并退出
```

### 修改端口

端口就是 `-addr` 中冒号后面的部分：

```bat
mock_server.exe -addr 127.0.0.1:9000    :: 仅本机访问 9000 端口
mock_server.exe -addr 0.0.0.0:9000      :: 局域网可访问 9000 端口（首次会弹防火墙授权）
```

也可以直接修改 `start.bat` / `start-lan.bat` / `restart.bat` 启动命令里的 `-addr`（三者默认都写 8080，只是监听地址不同）。

## 管理 REST API

管理界面调用这些接口（均在 `/admin/api` 下）：

```
GET    /admin/api/groups                列出分组（含规则数量）
POST   /admin/api/groups                新建分组 {name, slug, description}
PUT    /admin/api/groups/{id}           更新分组
DELETE /admin/api/groups/{id}           删除分组（分组下有规则时返回 409）
GET    /admin/api/rules                 列出规则（含分组、模式、校验状态、变量数、缓存统计）
POST   /admin/api/rules                 新建规则（必须提供 group_id 或 group_slug）
PUT    /admin/api/rules/{id}            更新规则
DELETE /admin/api/rules/{id}            删除规则（级联删除其缓存与副本；内置样例返回 400）
POST   /admin/api/rules/{id}/duplicate  复制规则（可选 {"name":"…","upstream_url":"…"}，默认「原名 副本」；传 upstream_url 时覆盖副本上游地址且不能与源规则相同；缓存不复制）
POST   /admin/api/rules/validate        校验规则，返回变量映射、示例请求、上游预览
GET    /admin/api/entries?rule_id=&q=&limit=&offset=   缓存条目列表
GET    /admin/api/entries/{hash}        缓存详情（含变量、请求/响应头与响应体）
GET    /admin/api/entries/{hash}/body   原始响应体（源本）
PUT    /admin/api/entries/{hash}        修改源本内容（status / content_type / body / body_base64 / blocks+delays）
POST   /admin/api/entries/{hash}/copy   按新命中变量复制缓存（{"vars":{"变量名":"新值"}}）
GET    /admin/api/entries/{hash}/variants              版本列表（源本 + 副本 + active_id）
POST   /admin/api/entries/{hash}/variants              新建副本（from / name）
GET    /admin/api/entries/{hash}/variants/{vid}        副本详情
PUT    /admin/api/entries/{hash}/variants/{vid}        修改副本（字段同源本，另支持 name）
DELETE /admin/api/entries/{hash}/variants/{vid}        删除副本
POST   /admin/api/entries/{hash}/variants/reorder      调整版本优先级（ids 首位生效）
PUT    /admin/api/entries/{hash}/sse    覆盖 SSE 事件块与回放间隔
DELETE /admin/api/entries/{hash}        删除单条缓存（含全部副本）
POST   /admin/api/flush                 {"rule_id":""} 清空全部或指定规则缓存
GET    /admin/api/logs?limit=20&offset=0&q=&method=&cache=
                                        分页请求日志，返回 {total, items, counts}
DELETE /admin/api/logs                  清空日志
GET    /admin/api/stats                 统计（条目数、占用、命中/透传/默认响应次数、命中率）
POST   /admin/api/export                导出 redirect.pack（{"group_ids":[…],"rule_ids":[…]}；字段省略 = 全选，含规则缓存与副本）
POST   /admin/api/import                导入 redirect.pack（整个文件作为请求体；分组按 slug 复用，规则按 ID 或「分组+路径+方法」匹配后更新）
```

新模型规则示例（Path 变量 → 上游 Header，`GET → POST`）：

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

## 项目结构

```
main.go                       启动、路由装配、优雅退出
main_test.go                  启动层测试
internal/                     业务实现（按职责分包，均带测试）
  store/                      SQLite 持久化：规则、缓存、日志、设置
  rule/                       规则模型、路径与模板编译、匹配、变量映射、缓存 Key
  proxy/                      缓存代理核心：singleflight、转发、回放、WebSocket 录制
  wsproto/                    RFC 6455 握手与帧编解码
  builtin/                    内置测试上游（builtin.mock）与 10 条样例规则
  admin/                      管理 REST API 与静态页面入口
cmd/demo-upstream/            演示上游服务（go run ./cmd/demo-upstream）
web/                          Vue 3 管理界面（go:embed 内嵌，无需构建）
  index.html
  style.css
  vue.global.prod.js
  js/
    main.js  store.js  api.js  ui.js  utils.js  icons.js
    views/                    概览、调试台、规则、缓存、日志、帮助、规则编辑器
docs/                         文档目录
  screenshots/                管理界面截图（README 与 SCREENSHOTS.md 引用）
  reports/                    历史验收与接口测试报告（按日期归档）
  CODE_REVIEW_REPORT.md       历史审查记录，仅供参考
  SCREENSHOTS.md              完整截图集与逐图说明
.github/workflows/ci.yml      CI：gofmt / go vet / go test / go build
.gitignore                    运行产物与本机配置
.gitattributes                行尾约定（bat 用 CRLF，其余 LF）
start.bat / restart.bat       本机启动、重新编译并重启
start-lan.bat                 局域网模式（需先设置管理令牌）
AGENTS.md / AGENT_LOG.md      代理协作约定与逐轮改动记录
```

技术栈：Go 标准库 + `modernc.org/sqlite`（纯 Go SQLite 驱动）+ Vue 3（本地内置）。

`mock_server.exe`、`mock_server.exe~`、`mock_server.db*`、`*.log` 是运行产物，已由 `.gitignore` 排除，不进入版本库。首次提交前不需要手工删除它们，`git status` 里不会出现。

## 文档

| 文档 | 内容 |
| --- | --- |
| [docs/SCREENSHOTS.md](docs/SCREENSHOTS.md) | 管理界面完整截图集与逐图说明 |
| [AGENT_LOG.md](AGENT_LOG.md) | 每次改动的目标、文件、验证与遗留 |
| [docs/reports/](docs/reports/README.md) | 历史项目分析、接口验收报告与可复用测试脚本 |
| [AGENTS.md](AGENTS.md) | 给编码代理的项目约定 |

## 注意事项

- `/admin` 前缀被管理端保留，规则本地路径不能以 `/admin` 开头
- 请求日志保留最近 1000 条，自动修剪
- 缓存中的请求头与 Key 展示会对 `Authorization` / `Cookie` / `X-Api-Key` / `X-Token` / `X-Auth-Token` 等凭据字段打码（Hash 仍使用原值，不影响缓存命中）；响应体按明文存 SQLite，请勿用于敏感生产数据
- 管理端默认无鉴权，因此默认只监听本机回环地址；暴露到局域网请设置 `MOCK_ADMIN_TOKEN`（或 `-admin-token`），否则同一网络内任何人都能改规则、读缓存与日志
- 请求日志里的 Query 会对凭据类参数打码，但路径与响应体仍按明文存库，请勿用于敏感生产数据
- 过期缓存由后台每 10 分钟清理一次（启动时也清一次），不依赖「被再次访问」
