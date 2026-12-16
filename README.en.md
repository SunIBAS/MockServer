# Mock Server — Dual-Request Caching Proxy & AI-Friendly Mock Server

[简体中文](README.md) | **English**

![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![SQLite](https://img.shields.io/badge/SQLite-Pure%20Go%20(No%20CGO)-003B57?logo=sqlite&logoColor=white)
![Vue 3](https://img.shields.io/badge/Admin%20UI-Vue%203%20Embedded-4FC08D?logo=vuedotjs&logoColor=white)
![MCP](https://img.shields.io/badge/MCP-JSON--RPC%202.0-6E56CF)
![License](https://img.shields.io/badge/License-MIT-green)
![CI](https://github.com/SunIBAS/MockServer/actions/workflows/ci.yml/badge.svg)

**Mock Server** is a single-binary local caching proxy and mock server written in Go—zero external runtime dependencies (pure-Go SQLite + embedded Vue 3 admin UI).

Use it both as a **programmable HTTP / SSE / WebSocket caching proxy** (dual-request mapping, editable cache, multi-version variants, replay) and as an **upstream-free mock backend** (Mock.js-style template engine, SQLite stateful CRUD datasets, scenario switching, declarative AI APIs, and built-in MCP Server).

---

## Table of Contents

- [Key Highlights](#key-highlights)
- [Architecture & Workflows](#architecture--workflows)
- [UI Previews](#ui-previews)
- [Quick Start](#quick-start)
- [Feature Guide](#feature-guide)
  - [1. Groups & Unified Entrypoint](#1-groups--unified-entrypoint)
  - [2. Dual-Request Model & Variables](#2-dual-request-model--variables)
  - [3. Four Operating Modes & Fallback](#3-four-operating-modes--fallback)
  - [4. Pure Mock Mode & Mock.js Template Engine](#4-pure-mock-mode--mockjs-template-engine)
  - [5. Stateful CRUD Datasets & Relations](#5-stateful-crud-datasets--relations)
  - [6. Cache Management, Variants & SSE Replay](#6-cache-management-variants--sse-replay)
  - [7. WebSocket Recording & Replay](#7-websocket-recording--replay)
  - [8. Universal CORS](#8-universal-cors)
  - [9. Built-in Sample Rules (`/redirect/mock`)](#9-built-in-sample-rules-redirectmock)
  - [10. AI Integration & MCP Server](#10-ai-integration--mcp-server)
  - [11. Multi-SQLite Storage, Online Migration & Pack Import/Export](#11-multi-sqlite-storage-online-migration--pack-importexport)
  - [12. Admin UI Overview](#12-admin-ui-overview)
- [CLI Flags & Port Configuration](#cli-flags--port-configuration)
- [Admin REST API Quick Reference](#admin-rest-api-quick-reference)
- [Project Structure & Tech Stack](#project-structure--tech-stack)
- [Documentation & Notes](#documentation--notes)

---

## Key Highlights

- **Dual-Request Orchestration**: Each rule defines both the **incoming mock request** (matching & variable capture) and the **upstream request** (forwarding & construction), linked by `${var}` names—allowing cross-location mapping (e.g., Path → Header, Body → Query) and cross-method translation (e.g., `GET → POST`).
- **Four Operating Modes**: Switch per rule between `normal` (cache + upstream), `passthrough` (always hit upstream and refresh cache), `intercept` (cache-only + fallback), and `mock` (local generation without upstream).
- **Mock.js Engine + Stateful CRUD Datasets**: Supports rule-key syntax, 30+ built-in placeholders, conditional scenarios, and SQLite-backed datasets with `auto_crud` (5 CRUD endpoints in one declaration), field validation, composite unique constraints, derived fields, and batch updates.
- **Editable Cache & Response Variants**: Edit text/JSON/numeric responses inline, replace binary files, or edit SSE events & delays individually. Maintain multiple response variants per cache entry, drag-to-reorder active playback priority, batch-delete by key pattern with dry-run preview, and clone entries with new variables.
- **SSE & WebSocket Record/Replay**: Stream and record SSE events with `burst` or `interval` replay; one-click WebSocket passthrough recording into reusable conversation groups for deterministic local replay.
- **AI-Native & Built-in MCP Server**: Serves `/admin/ai.md` for AI agents, provides 7 ready-to-use prompt templates in the UI, exposes declarative `POST /admin/api/ai/apply`, and ships a zero-dependency MCP Server (Streamable HTTP `/admin/mcp` and stdio `-mcp`, 8 tools).
- **Multi-SQLite Storage & Safe Migration**: Separates system DB from cache DBs, supports creating cache DBs on any disk path, binding per group, and 4-phase idempotent migration (`copy → verify → rebind → cleanup`) with crash recovery.
- **Single-File Delivery**: Vue 3 admin UI is embedded via `//go:embed web`—no Node/npm required, works completely offline, with universal CORS enabled on proxy routes.

---

## Architecture & Workflows

### System Architecture

```mermaid
flowchart TB
    Client["Frontend / curl / Mobile / WS Client"]
    AITool["AI Agents (Claude / Cursor / Codex)"]
    Browser["Admin Web UI /admin/"]

    subgraph Server["Mock Server (Single Go Binary)"]
        CORS["CORS Middleware (Echo Origin + 204 Preflight)"]
        Proxy["Proxy & Mock Core (internal/proxy)\nsingleflight · forward · replay · SSE · WS"]
        Rule["Rule Engine (internal/rule)\ndual-request match · variables · validate · cache key"]
        MockGen["Template Engine (internal/mockgen)\nMock.js syntax · placeholders · conditional scenarios"]
        Dataset["Dataset Engine (internal/dataset)\npagination · filter · validation · derived fields · CRUD"]
        Admin["Admin REST API & Embedded UI\ninternal/admin + web/"]
        MCP["MCP Server (internal/mcp)\n/admin/mcp (HTTP) & -mcp (stdio)"]
        Builtin["In-Process Virtual Upstream (builtin.mock)\n10 built-in sample rules"]
    end

    subgraph Storage["Multi-SQLite Storage (WAL Mode, Pure Go)"]
        SysDB[("System DB (system.db)\ngroups · rules · datasets · logs · settings")]
        CacheDB1[("Default Cache DB (cache.db)\ncache entries · response variants")]
        CacheDBN[("Extra Cache DBs (Any Path)\nper-group binding · 4-phase migration")]
    end

    Upstream["Real Upstream (HTTP / SSE / WS)"]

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

### Dual-Request `${var}` Mapping

```mermaid
flowchart LR
    subgraph Local["Incoming Request (Capture)"]
        L1["Method: GET"]
        L2["Path: /api/items/${id}"]
        L3["Query: lang=${lang}"]
        L4["Header: X-Tenant: ${tenant}"]
    end

    subgraph Map["Variable Binding & Validation"]
        V1["${id}"]
        V2["${lang}"]
        V3["${tenant}"]
    end

    subgraph Up["Upstream Request (Use)"]
        U1["Method: POST"]
        U2["Path: /v1/${tenant}/detail"]
        U3["Header: X-Item-Id: ${id}"]
        U4["JSON Body: { locale: '${lang}' }"]
    end

    L2 --> V1 --> U3
    L3 --> V2 --> U4
    L4 --> V3 --> U2
```

### Request Flow Across Four Modes

```mermaid
flowchart TD
    Req["Incoming /redirect/{group}/{path}"] --> Match{"Matched enabled rule?"}
    Match -->|"No"| Pass["404 Not Found\nX-Cache: PASS"]
    Match -->|"Yes"| Mode{"Rule Mode"}

    Mode -->|"normal"| NCache{"Cache enabled & hit?"}
    NCache -->|"Yes (valid & non-5xx or active variant)"| NHit["Return cache / variant\nX-Cache: HIT"]
    NCache -->|"No"| NUp["Fetch upstream (singleflight)"]
    NUp -->|"OK"| NWrite["Store cache by status\nX-Cache: MISS / BYPASS"]
    NUp -->|"Error or 5xx"| Fall["Fallback enabled? → Return fallback (FALLBACK)\nOtherwise return upstream error / 502"]

    Mode -->|"passthrough"| PUp["Always fetch upstream"]
    PUp -->|"OK"| PWrite["Refresh original cache (keep variants)\nX-Cache: PASSTHROUGH"]
    PUp -->|"Error or 5xx"| Fall

    Mode -->|"intercept"| ICache{"Cache hit?"}
    ICache -->|"Yes"| IHit["Return cache / variant\nX-Cache: HIT"]
    ICache -->|"No"| Fall

    Mode -->|"mock"| MType{"Bound to Dataset?"}
    MType -->|"Yes (normal scenario)"| MDS["Execute SQLite Dataset CRUD\nX-Cache: MOCK"]
    MType -->|"No / Override scenario"| MGen["Resolve conditional scenario + Mock.js render\nPersist if cache_enabled (MOCK / HIT)"]
```

---

## UI Previews

Open **`http://127.0.0.1:8080/admin/`** after starting the server. All static assets are embedded in the binary. The admin UI is bilingual (中文 / English); click **EN / 中文** at the top right to switch. The choice is stored locally in your browser and never affects your rules or data.

### Proxy, Debugging & Observability

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/overview.png" alt="Overview"></td>
    <td width="50%"><img src="docs/screenshots/console.png" alt="Console"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>Overview</b>: Listen address, hit-rate ring, cache size & recent traffic</sub></td>
    <td align="center"><sub><b>Console</b>: Postman-style tester, template params, history snapshots & cURL</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/rules.png" alt="Rules"></td>
    <td width="50%"><img src="docs/screenshots/rule-editor.png" alt="Rule Editor"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>Rules & Groups</b>: Group filter cards, mode switch, WS marker & cache counts</sub></td>
    <td align="center"><sub><b>Rule Editor</b>: Dual-request builder, ${} autocomplete & live validation</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/cache.png" alt="Cache"></td>
    <td width="50%"><img src="docs/screenshots/logs.png" alt="Logs"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>Cache</b>: Key parts, variants, storage usage & batch delete by key</sub></td>
    <td align="center"><sub><b>Logs</b>: 8 cache-status counters, filters, replay & jump to cache</sub></td>
  </tr>
</table>

### AI Collaboration, Datasets & Multi-DB Settings

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/prompts.png" alt="AI Prompts"></td>
    <td width="50%"><img src="docs/screenshots/datasets.png" alt="Datasets"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>AI Prompts</b>: 7 scenario templates generating ready-to-paste agent prompts</sub></td>
    <td align="center"><sub><b>Datasets</b>: Stateful CRUD metadata, bound rules, records & one-click reset</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/relations.png" alt="Relations"></td>
    <td width="50%"><img src="docs/screenshots/settings.png" alt="Settings"></td>
  </tr>
  <tr>
    <td align="center"><sub><b>Relations</b>: Many-to-one rule ↔ dataset view with missing-dataset rebuild</sub></td>
    <td align="center"><sub><b>Settings</b>: Runtime config, multi-SQLite management, migration & WAL checkpoint</sub></td>
  </tr>
</table>

> See **[docs/SCREENSHOTS.md](docs/SCREENSHOTS.md)** for the full 16-screenshot gallery (including cache detail, variants, rule templates, help center, and mobile layout).

---

## Quick Start

### 1. Build & Run

```bash
# Run directly with Go
go run .

# Or build a standalone binary
go build -o bin/mock_server .       # Linux / macOS
go build -o bin\mock_server.exe .   # Windows
```

On Windows, double-click scripts are also provided:
- `build-start.bat` — Build `bin\mock_server.exe` and restart (forwards to `scripts\restart.bat`)
- `scripts\build.bat` — Build only
- `scripts\start.bat` — Start existing binary (`127.0.0.1:8080`)
- `scripts\start-lan.bat` — Start on `0.0.0.0:8080` for LAN access

Default endpoints:
- **Admin UI**: <http://127.0.0.1:8080/admin/>
- **AI Agent Guide**: <http://127.0.0.1:8080/admin/ai.md>
- **Help**: `mock_server -h`

> **Priority of listen address**: explicit `-addr` flag > address saved in Admin UI **Settings** > default `127.0.0.1:8080`.
> **Database files**: defaults to `data/system.db` (system) + `data/cache.db` (default cache). Legacy single-file databases (`data/mock_server.db`) are automatically split on first launch without data loss.

### 2. Verify in 30 Seconds

10 built-in sample rules under `/redirect/mock` work immediately with no external upstream:

```bash
# Built-in JSON cache (1st request MISS, 2nd request HIT with identical nonce)
curl -i http://127.0.0.1:8080/redirect/mock/json
curl -i http://127.0.0.1:8080/redirect/mock/json

# Built-in SSE stream recording & replay
curl -N http://127.0.0.1:8080/redirect/mock/sse

# Or test external forwarding with the bundled demo upstream
go run ./cmd/demo-upstream
curl -i http://127.0.0.1:8080/redirect/demo/api/3000/0/0/1
```

### 3. Security for LAN Sharing

`/admin/api/*` and `/admin/mcp` are open by default for frictionless localhost development. **Always set an admin token before exposing to a LAN:**

```bash
export MOCK_ADMIN_TOKEN="your-strong-secret"
./bin/mock_server -addr 0.0.0.0:8080
```

- When set (via `MOCK_ADMIN_TOKEN`, `-admin-token`, or Settings UI), admin APIs and `/admin/mcp` require `Authorization: Bearer <token>` (or `X-Admin-Token` header / session cookie).
- All mutating admin endpoints (`POST` / `PUT` / `DELETE`) enforce same-origin checks (`Origin` / `Sec-Fetch-Site`) to prevent CSRF from other browser tabs.

---

## Feature Guide

### 1. Groups & Unified Entrypoint

Every rule belongs to a group and is exposed under:

```text
/redirect/{group_slug}{rule_local_path}
```

- Group slugs allow lowercase letters, digits, and hyphens (`1–40` chars).
- Deleting a group that still contains rules is rejected (`409`).
- Each group binds to a cache SQLite database (defaults to `cache.db`) and can be migrated to another cache DB at any time.

### 2. Dual-Request Model & Variables

| Syntax | Meaning |
| --- | --- |
| `${id}` | Capture or reference variable `id` (`[A-Za-z_][A-Za-z0-9_]*`) |
| `${*rest}` | Capture remaining path segments (may span `/`); only allowed at the end of local path |
| `\${literal}` or `$${literal}` | Escaped literal `${literal}` |

- **Capture sources**: Path segments, Query/Header/Form matchers, JSON Body templates, and JSON dot-path extractors (`var = a.b.c`).
- **Validation**: By default, captured variables and upstream-used variables must match strictly (toggle `allow_match_only` to allow match-only variables with a warning). Duplicate capture sources, invalid JSON/URL/headers, or invalid method/body combinations are flagged in real time.
- **Cross-method support**: e.g., `GET → POST` (construct upstream body from path/query/header vars) or `POST → GET` (move body fields into upstream path/query/headers).

### 3. Four Operating Modes & Fallback

| Mode | Value | Behavior | `X-Cache` Header |
| --- | --- | --- | --- |
| **Normal** | `normal` | Serve from cache on hit; otherwise fetch upstream and cache | `HIT` / `MISS` / `BYPASS` |
| **Passthrough** | `passthrough` | Always fetch upstream; refresh original cache entry (variants kept) | `PASSTHROUGH` |
| **Intercept** | `intercept` | Cache-only, never contacts upstream; returns fallback on miss | `HIT` / `FALLBACK` |
| **Mock** | `mock` | Local generation via Mock.js templates or stateful CRUD datasets | `MOCK` / `HIT` |

**Fallback response** (custom status, Content-Type, headers, body; can be loaded from any cache entry in one click) triggers on upstream network failure/timeout, upstream `5xx`, or `intercept` cache miss / cached `5xx`.

### 4. Pure Mock Mode & Mock.js Template Engine

In `mode = "mock"`, no upstream is needed:

- **Mock.js key rules**: `list|10`, `list|5-15`, dynamic `list|${pageSize|10}`, `role|1: [...]`, `id|+1`, `age|18-60`, `price|10-99.2`, `active|1`, `stars|3`.
- **Request interpolation**: `${id}`, defaults `${q|all}`, typed coercion `${int:page|1}`.
- **30+ built-in placeholders**: `@cname`, `@name`, `@email`, `@phone`, `@uuid`, `@image`, `@ctitle`, `@cparagraph`, `@datetime`, `@iso`, `@iso_now`, `@date_ago(n[, iso|datetime])`, `@date_range`, etc.
- **Named & Conditional Scenarios**: Define multiple scenarios (e.g., `default`, `empty`, `unauthorized`, `error_500`), switch on rule cards, or auto-select via `conditional_scenarios` based on missing/invalid Query or Header presence (exposed via `X-Mock-Scenario`).
- **Optional persistence**: Toggle `cache_enabled` to persist generated output or regenerate dynamically on every request; optional `delay_ms` simulates latency.

### 5. Stateful CRUD Datasets & Relations

Built on SQLite (`internal/dataset`) for realistic persistent CRUD workflows:

- **One-shot `auto_crud`**: Declaring a dataset with `auto_crud` via `POST /admin/api/ai/apply` automatically creates 5 rules (List, Detail, Create, Patch, Delete).
- **Rich querying**: `page`/`pageSize` pagination, whitelisted exact filters, keyword search (`search`/`q`/`keyword`), sorting (`-field`, `field:desc`, `order`), and `data`/`code`/`raw` response envelopes.
- **Declarative constraints & actions**:
  - `field_rules` (validation with `422` field errors), `required_fields`, `unique_fields`, and composite `unique_constraints` (`409`).
  - `patch_fields` whitelist, `conventions` (pagination clamping, DELETE status, ID prefix/start, prepend-on-create, daily seed), `derived_fields` (e.g., auto-fill timestamp on status change), `preset` (bodyless fixed actions), and `patch_all` (bulk update by query).
- **Rule ↔ Dataset Relations**: Rules reference datasets logically by name (resolved in order: same-group dataset → global ungrouped dataset). Deleting a rule keeps the dataset; deleting a referenced dataset returns `409` with bound rules unless confirmed with `?force=1`. The **Relations** page visualizes all bindings and lets you rebuild missing datasets in one click.

### 6. Cache Management, Variants & SSE Replay

- **Cache Keys**: Default SHA-256 combines rule ID, method, captured variables, upstream URL, body hash, and sensitive passthrough headers. Custom key parts let you exclude volatile params (e.g., share map tile cache across different `token` values while still forwarding the client's real token upstream).
- **Singleflight & Sanitization**: Concurrent identical misses coalesce into a single upstream call; auth headers and credential query params are redacted in UI/logs; upstream `Set-Cookie` headers are stripped from cache storage and replay.
- **Editing, Variants & Batch Cleanup**:
  - Edit text/JSON/numeric bodies inline (up to 4 MB), replace binary bodies via file upload, or clone an entry under new variable values.
  - Create multiple **response variants** per entry, drag to set playback priority (top item wins; active `5xx` variants replay as-is for error testing).
  - View total storage usage (original + all variants) for current filters and batch-delete by key (`contains`/`prefix`/`suffix`/`exact`) with `dry_run` preview.
- **SSE Streaming**: Automatically records `text/event-stream` responses into a single cache entry (continues recording in background if the client disconnects early), replays in `burst` or `interval` mode (`X-SSE-Cache: RECORD/REPLAY`), and supports per-event editing & delay tuning (up to 2 MB).

### 7. WebSocket Recording & Replay

Built on an internal RFC 6455 implementation (`internal/wsproto`):

- Click **WebSocket** on any rule card: if no conversation groups exist yet, it switches to `passthrough` so one live session with the upstream automatically records `client message → server frames` (plus `unsolicited` welcome frames). Switch back to `normal`/`intercept` for deterministic local replay.
- Supports `exact`, `contains`, `regex`, and `json` (dot-path) inbound matchers, `text` & `binary` (Base64) frames, per-frame `delay_ms`, drag-to-reorder, and optional auto-close after playback (max frame size 8 MB).

### 8. Universal CORS

All proxy routes (excluding `/admin`) automatically echo the request `Origin`, set `Access-Control-Allow-Credentials: true` and `Vary: Origin`, respond `204` to preflight `OPTIONS` (including Chrome Private Network Access), expose `X-Cache*` / `X-Mock-*` / `X-SSE-Cache` / `X-WS-Groups` headers, and strip duplicate upstream `Access-Control-*` headers.

### 9. Built-in Sample Rules (`/redirect/mock`)

Seeded idempotently at startup against the in-process virtual upstream `builtin.mock` (protected from deletion):

| Entrypoint | Method | Demonstrates |
| --- | --- | --- |
| `/redirect/mock/json` | `GET` | JSON caching (TTL 300s, stable `nonce` on hit) |
| `/redirect/mock/echo?foo=bar` | `GET` | Echo method, path, query & redacted headers |
| `/redirect/mock/echo` | `POST` | Passthrough echo with parsed `body_json` |
| `/redirect/mock/sse` | `GET` | 5 SSE events (300ms interval), record & interval replay |
| `/redirect/mock/status/${code}` | `GET` | Path variable, caches only 200 & 404 |
| `/redirect/mock/delay` | `GET` | 800ms upstream latency, cache disabled |
| `/redirect/mock/binary` | `GET` | 256-byte binary payload, TTL 600s |
| `/redirect/mock/ws` | `WS` | Unsolicited greeting; replies to `hi` / `hello` |
| `/redirect/mock/intercept` | `GET` | Intercept mode with fallback response |
| `/redirect/mock/fail` | `GET` | Upstream 500 handled by fallback response |

### 10. AI Integration & MCP Server

```mermaid
sequenceDiagram
    participant Dev as Developer
    participant AI as AI Agent (Claude / Cursor / Codex)
    participant MS as Mock Server

    Dev->>AI: Paste prompt from "AI Prompts" UI (or connect MCP)
    AI->>MS: Read /admin/ai.md or call mock_get_schema
    AI->>MS: Inspect existing groups & rules
    AI->>MS: POST /admin/api/ai/apply or mock_apply (idempotent)
    AI->>MS: Send real HTTP requests to /redirect/{group}/...
    MS-->>AI: Return live response & X-Cache headers
    AI-->>Dev: Report verified endpoints & test results
```

- **Zero-config Prompt Workflow**: Open **AI Prompts** (`#/prompts`) in the Admin UI—choose from 7 templates (including **Auto-discover project & fill missing APIs**), enter a group name, and copy the generated prompt.
- **Native MCP Server** (JSON-RPC 2.0):
  - **Streamable HTTP**: `POST /admin/mcp` (`GET /admin/mcp` returns server/tool metadata).
  - **stdio**: `mock_server -mcp -db data/system.db`.
  - **8 Built-in Tools**: `mock_get_schema`, `mock_apply`, `mock_preview`, `mock_list_rules`, `mock_switch_scenario`, `mock_dataset_inspect`, `mock_dataset_reset`, `mock_recent_logs`.

### 11. Multi-SQLite Storage, Online Migration & Pack Import/Export

- **Storage Separation**: System DB (`system.db`) holds groups, rules, datasets, logs, and settings; cache DBs (`cache.db` + any custom disk paths) store cache entries and variants.
- **4-Phase Safe Migration**: Rebinding a group's cache DB previews count/bytes and runs `copy → verify → rebind → cleanup`. Migration state is persisted in `settings` so interrupted migrations can be resumed idempotently from **Settings**.
- **WAL & Backups**: All DBs use WAL mode. Stop the server before copying `.db`, or copy `.db` + `-wal` + `-shm` together, or click **Checkpoint WAL** (`POST /admin/api/maintenance/checkpoint`) beforehand.
- **`redirect.pack` Import/Export**: Export selected groups, rules, cache entries, and variants into a single JSON pack and import idempotently elsewhere.

### 12. Admin UI Overview

All admin views support reverse-proxy subpaths (preserve the `/admin/` prefix with trailing slash):

`Overview` · `AI Prompts` · `Console` · `Rules` · `Rule Editor` · `Datasets` · `Relations` · `Cache` · `Logs` · `Settings` · `Help`

---

## CLI Flags & Port Configuration

```text
-addr              Listen address host:port (default 127.0.0.1:8080)
-db                System SQLite file path (default data/system.db)
-max-body          Max request/response body size in MB (default 32)
-upstream-timeout  Upstream timeout (default 30s; SSE streams exempt)
-admin-token       Admin auth token (defaults to env MOCK_ADMIN_TOKEN; protects /admin/api/* & /admin/mcp)
-mcp               Run in MCP stdio mode (JSON-RPC 2.0 over stdin/stdout, no HTTP server)
-h, --help         Show help and exit
```

---

## Admin REST API Quick Reference

All endpoints live under `/admin/api` (plus `/admin/mcp` for MCP HTTP):

- **Groups & Migration**: `GET/POST /groups`, `PUT/DELETE /groups/{id}`, `GET /groups/{id}/cache-preview`, `POST /groups/{id}/migrate-db`
- **Rules**: `GET/POST /rules`, `PUT/DELETE /rules/{id}`, `POST /rules/{id}/duplicate`, `POST /rules/validate`
- **Cache & Variants**: `GET /entries`, `POST /entries/batch-delete`, `GET/PUT/DELETE /entries/{hash}`, `GET /entries/{hash}/body`, `PUT /entries/{hash}/sse`, `POST /entries/{hash}/copy`, `POST /flush`, `GET/POST /entries/{hash}/variants`, `GET/PUT/DELETE /entries/{hash}/variants/{vid}`, `POST /entries/{hash}/variants/reorder`
- **Logs & Stats**: `GET/DELETE /logs`, `GET /stats`
- **AI, Datasets & MCP**: `GET /ai/schema`, `POST /ai/preview`, `POST /ai/apply`, `GET/POST /datasets`, `GET/DELETE /datasets/{id}`, `POST /datasets/{id}/reset`, `GET/POST /admin/mcp`
- **Config, Multi-DB & Pack**: `GET/PUT /config`, `POST /config/clear-token`, `GET/POST /sqlite-dbs`, `DELETE /sqlite-dbs/{id}`, `GET /sqlite-dbs/{id}/default-preview`, `POST /sqlite-dbs/{id}/set-default`, `GET /migrations`, `POST /migrations/resume`, `POST /maintenance/checkpoint`, `POST /export`, `POST /import`

> For exact payload schemas and examples, see the [Chinese README](README.md#管理-rest-api-速查) or `/admin/ai.md`.

---

## Project Structure & Tech Stack

- **Stack**: Go 1.26 standard library + `modernc.org/sqlite` (pure Go, no CGO) + Vue 3 (embedded, no build step).

```text
mock_server/
├── main.go                       Entrypoint, CLI flags, routing, graceful shutdown
├── internal/
│   ├── rule/                     Dual-request spec, path/template compiler, validation, cache key
│   ├── proxy/                    Proxy core: singleflight, forwarding, mock mode, SSE/WS, CORS
│   ├── mockgen/                  Mock.js template engine & 30+ built-in placeholders
│   ├── dataset/                  Stateful SQLite CRUD dataset engine
│   ├── store/                    Multi-SQLite storage, 4-phase migration & pack import/export
│   ├── mcp/                      MCP JSON-RPC 2.0 server (HTTP & stdio)
│   ├── wsproto/                  RFC 6455 WebSocket handshake & framing
│   ├── builtin/                  In-process virtual upstream (builtin.mock) & 10 samples
│   └── admin/                    Admin REST API, AI endpoints, auth & static UI handler
├── cmd/demo-upstream/            Local demo upstream server
├── web/                          Embedded Vue 3 Admin UI & ai.md
├── scripts/                      Windows build/start/restart/LAN helper scripts
├── docs/                         Documentation, screenshots & historical reports
└── .github/workflows/ci.yml      CI: gofmt / go vet / go test / go build
```

---

## Documentation & Notes

- **[README.md](README.md)** — Full Chinese documentation
- **[CONTRIBUTING.md](CONTRIBUTING.md)** — Development setup, pre-PR checks & pull request process
- **[SECURITY.md](SECURITY.md)** — Security policy & private vulnerability reporting
- **[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)** — Contributor Covenant 2.1
- **[CHANGELOG.md](CHANGELOG.md)** — Release notes (Keep a Changelog)
- **[web/ai.md](web/ai.md)** (`/admin/ai.md`) — AI agent integration guide & capability boundaries
- **[docs/SCREENSHOTS.md](docs/SCREENSHOTS.md)** — Complete 16-screenshot UI gallery
- **[AGENT_LOG.md](AGENT_LOG.md)** — Per-turn engineering changelog
- **Notes**: `/admin` is reserved and cannot be used as a rule path prefix. Request logs keep the latest 1,000 entries; expired cache is purged every 10 minutes. Response bodies are stored in plain text in SQLite—do not use for sensitive production data. Rebuild with `go build` after editing files under `web/`.

---

## License

This project is licensed under the [MIT License](LICENSE), Copyright (c) 2026 SunIBAS. Issues and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) for how to get involved.
