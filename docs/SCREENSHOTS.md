# 管理界面截图集

本目录（[`docs/screenshots/`](screenshots/)）保存 Mock Server 管理界面的截图，供 README 与本文档引用。

- 截图环境：Windows 11，Chrome 159 无头模式，视口 **1280×900**（移动端为 **390×844**）。
- 数据来源：全新临时数据库 + 启动时写入的内置测试样例，另发了几次演示请求，因此存在少量缓存条目与日志。所有路径、变量值均为演示数据。
- 截图会随界面改动过时。改动前端后请按文末步骤重新生成，并替换同名文件。

## 目录

1. [概览](#概览)
2. [调试台](#调试台)
3. [规则与分组](#规则与分组)
4. [新建规则](#新建规则)
5. [规则编辑器（上半部分）](#规则编辑器上半部分)
6. [规则编辑器（缓存与校验）](#规则编辑器缓存与校验)
7. [缓存列表](#缓存列表)
8. [缓存详情（含响应版本）](#缓存详情含响应版本)
9. [请求日志](#请求日志)
10. [帮助中心](#帮助中心)
11. [帮助页 · AI 接入](#帮助页--ai-接入)
12. [AI 提示词](#ai-提示词)
13. [有状态数据集](#有状态数据集)
14. [关联关系](#关联关系)
15. [设置与多库存储](#设置与多库存储)
16. [移动端布局](#移动端布局)

## 概览

![概览](screenshots/overview.png)

顶部卡片合并了服务状态、监听地址、分组/规则状态、缓存体积与最近请求；右侧是缓存命中率圆环。下方是规则数、缓存条目、命中率与请求总数，以及按缓存行为拆分的「请求构成」条形图。

## 调试台

![调试台](screenshots/console.png)

类 Postman 的请求面板：方法选择器、路径输入、入口分组快捷按钮、参数/Headers/Body 标签页。发送后显示状态码、耗时、`X-Cache` 标记、响应体与 Key/缓存入口；左侧是仅存于浏览器的历史记录。

## 规则与分组

![规则与分组](screenshots/rules.png)

分组与规则合并在同一页。顶部可新建/编辑/删除分组并按分组筛选；下方每张规则卡展示开关、运行模式、本服务入口、上游地址、变量数、缓存条目数与更新时间，右侧是试用、编辑、复制、删除操作。

## 新建规则

![新建规则](screenshots/new-rule.png)

新建时先选起步模板（空白 / JSON 接口缓存 / 带路径变量 / POST + JSON），再填名称、选分组。模板只写常用默认值，进入编辑器后可以全部修改。

## 规则编辑器（上半部分）

![规则编辑器上半部分](screenshots/rule-editor.png)

顶部可选择分组、运行模式（正常 / 透传 / 拦截）与协议（HTTP / WebSocket），并实时显示最终入口 `/redirect/{分组}{路径}`。其下是方法映射和左右两栏：本服务请求（如何匹配）与上游请求（如何转发）。

## 规则编辑器（缓存与校验）

![规则编辑器下半部分](screenshots/rule-editor-lower.png)

下方左侧是「缓存与高级」：启用缓存、优先级、TTL、SSE 回放方式、仅缓存的状态码与缓存 Key 组成；右侧是「校验与预览」，显示校验结论、示例请求与预览上游请求。页面底部固定「保存 / 取消」工具栏，滚动到任意位置都能保存。

## 缓存列表

![缓存列表](screenshots/cache.png)

顶部统计条目总数、当前筛选与命中次数；支持按 Key、目标 URL、规则名搜索，按规则筛选，切换每页条数。表格展示状态码、方法、Key 组成、目标 URL、规则、大小、命中次数、创建与过期时间。

## 缓存详情（含响应版本）

![缓存详情](screenshots/cache-detail.png)

右侧抽屉展示缓存 Key、目标 URL、请求与响应快照。「响应版本」面板把源本与副本按优先级排列，第一位用于回放；可新建副本、改名、删除、拖拽排序，或直接编辑内容 / 替换二进制文件。底部提供「按新变量复制」与删除条目。

## 请求日志

![请求日志](screenshots/logs.png)

顶部统计 8 种缓存行为（全部 / HIT / MISS / BYPASS / PASS / PASSTHROUGH / FALLBACK / 异常），点击可筛选。表格显示时间、方法、路径、命中的规则、缓存标记、状态码、耗时与错误；支持搜索、方法/缓存筛选、分页、自动刷新与重放。

## 帮助中心

![帮助中心](screenshots/help.png)

内置完整使用说明：快速开始、核心概念、内置测试样例、变量与缓存 Key、缓存/SSE/版本、导入导出、WebSocket 回放、CORS 与常见问题。左侧目录可跳转，动图内容全部为静态文字与示例。

## 帮助页 · AI 接入

![帮助页 AI 接入](screenshots/help-ai.png)

帮助页新增「AI 接入」一节：显示当前服务的 `ai.md` 地址、AI 能完成的步骤、权限与安全提醒，并提供打开文档和复制提示词的按钮。文档内容见 [`web/ai.md`](../web/ai.md)，运行中的服务直接在 `/admin/ai.md` 提供它。

## AI 提示词

![AI 提示词](screenshots/prompts.png)

内置 7 种场景模板（自动识别项目并补全接口、有状态 CRUD、仪表盘统计、登录/鉴权、分页筛选、状态派生动作、批量操作），填写分组名称与参数后实时生成可直接交给 AI 代理的完整提示词。

## 有状态数据集

![有状态数据集](screenshots/datasets.png)

展示 AI 通过 `POST /admin/api/ai/apply` 或 API 声明的 SQLite 有状态数据集，包含记录总数、主键与必填字段、绑定的全部 CRUD 规则，支持查看种子模板/高级配置/当前数据，以及一键重置与删除。

## 关联关系

![关联关系](screenshots/relations.png)

独立展示「规则 ↔ 数据集」的多对一逻辑关联，统计数据集、已引用规则、未引用数据集与缺失引用数量，支持按关键字/分组/绑定状态筛选，并在数据集缺失时一键按规则重建。

## 设置与多库存储

![设置与多库存储](screenshots/settings.png)

在线配置监听地址、请求/响应体上限、上游超时与管理令牌；管理已登记的系统库与多缓存 SQLite 文件，支持在任意磁盘路径新建缓存库、切换默认库、按分组迁移缓存以及备份前一键合并 WAL。

## 移动端布局

![移动端规则页](screenshots/mobile-rules.png)

窄屏（390×844）下顶栏导航收起为图标，按钮换行排列，分组卡片、筛选器与统计卡改为单列或两列，内容优先出现在首屏。

## 重新生成截图

截图使用无头 Chrome 直接打开管理界面，不依赖预览面板或其他窗口，因此不会带入窗口浮层。

```bash
# 1) 用临时数据库启动一个隔离实例（不要用正在使用的 8080）
go build -o mock_server.exe .
./mock_server.exe -addr 127.0.0.1:18089 -db /tmp/mock_docs.db

# 2) 产生一些缓存条目与日志（可选，但截图更完整）
curl -s -o /dev/null http://127.0.0.1:18089/redirect/mock/json
curl -s -o /dev/null "http://127.0.0.1:18089/redirect/mock/echo?foo=bar"
curl -s -o /dev/null http://127.0.0.1:18089/redirect/mock/status/404
curl -s -o /dev/null http://127.0.0.1:18089/redirect/mock/delay
curl -s -o /dev/null http://127.0.0.1:18089/redirect/mock/binary

# 3) 逐页截图（每页使用独立的临时 profile，避免多次启动互相干扰）
"/c/Program Files/Google/Chrome/Application/chrome.exe" \
  --headless=new --disable-gpu --hide-scrollbars --no-first-run \
  --user-data-dir=/tmp/chrome-shot-overview --window-size=1280,900 \
  --virtual-time-budget=4000 \
  --screenshot="E:\\projects\\mock_server\\docs\\screenshots\\overview.png" \
  "http://127.0.0.1:18089/admin/#/overview"
```

把路径换成 `#/console`、`#/rules`、`#/cache`、`#/logs`、`#/help` 即可截其余页面。规则编辑器需要规则 ID（从 `/admin/api/rules` 获取），地址形如 `#/rules/<id>`。

需要交互的截图（缓存详情、新建规则弹窗）可先用 `--remote-debugging-port=9223` 启动无头 Chrome，再通过 CDP 执行点击：

```bash
# 打开缓存页后点击第一行
document.querySelector('tbody tr.clickable').click()
# 规则页点击「新建规则」
[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '新建规则').click()
```

写完截图后停止临时实例并删除 `/tmp/mock_docs.db*` 与临时 Chrome profile。
