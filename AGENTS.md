# AGENTS.md

本文件供 AI 编码代理使用。修改前先读本文件与 `README.md`；改动完成后必须按末节写 `AGENT_LOG.md`。

## 项目概览

- Mock Server：Go 编写的本地缓存代理。每条规则同时描述「本服务请求」与「上游请求」，通过 `${变量名}` 关联；支持正常/透传/拦截三种模式、任意跨域、WebSocket 录制与回放、SQLite 持久化。
- 入口：`main.go`；管理界面在 `web/`，通过 `//go:embed web` 在编译时嵌入二进制。
- 运行：`go run .`，或 `mock_server.exe`（默认 `127.0.0.1:8080`，管理台 `/admin/`）。
- 构建：`go build -o mock_server.exe .`；`restart.bat` 会先结束本目录的 `mock_server.exe` 再重新编译，`start.bat` 直接运行现有 exe。
- 测试：`go test ./...`。
- 演示上游：`go run ./cmd/demo-upstream`。

## 目录

- `internal/rule/`：规则模型、路径与模板编译、变量映射、缓存 Key。
- `internal/proxy/`：缓存代理核心（singleflight、转发、回放、WebSocket 录制/回放）。
- `internal/store/`：SQLite 存储（规则/缓存/请求日志/设置）。
- `internal/wsproto/`：RFC 6455 握手与帧编解码。
- `internal/builtin/`：内置测试样例与进程内虚拟上游 `builtin.mock`。
- `internal/admin/`：管理 REST API。
- `web/`：Vue 3 管理界面（内嵌，无独立构建步骤）。
- `cmd/demo-upstream/`：本地演示上游。
- `docs/`：历史审查、项目分析与接口验收报告（`docs/reports/`）。

## 编码约定

- 遵循现有风格，改动最小、聚焦，不做无关重构。
- 改前端 `web/` 后必须重新 `go build` 才生效（没有 dev server）。
- 改接口、规则语义或缓存行为时，同步更新 `README.md` 与管理界面「帮助」内容，保持三者一致。
- 内置样例（`/redirect/mock` 分组）由启动时幂等写入，不可删除；不要改成可删除。

## 交易数据与产物

- `mock_server.db`、`mock_server.db-wal`、`mock_server.db-shm`、`mock_server.exe`、`mock_server.exe~`、`*.log` 都是运行产物，不纳入版本控制，不手工编辑。
- `docs/CODE_REVIEW_REPORT.md` 是历史审查记录，只作参考，不是当前缺陷清单。

## 修改记录（每轮必做）

任何 AI/代理修改仓库内文件（代码、配置、文档、脚本）后，**结束本轮前**必须在根目录 `AGENT_LOG.md` 顶部追加一条记录，包含：

1. 时间（`YYYY-MM-DD HH:MM`）与执行者（工具/模型，未知写 `unknown`）；
2. 目标（一句话）；
3. 改动（逐个文件 + 新增/修改/删除）；
4. 验证（实际执行的命令与结果；未验证必须写明原因）；
5. 遗留（风险/下一步；没有写「无」）。

只读分析、只回答问题、未改动任何文件时不写。记录只写事实，不写推测；禁止出现密钥、令牌、账号。