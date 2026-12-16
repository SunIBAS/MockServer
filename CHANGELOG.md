# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-16

Initial public release.

### Added

- Single-binary Go caching proxy and mock server with pure-Go SQLite and an embedded Vue 3 admin UI (no Node/npm, no CGO).
- Dual-request rule model: local request matching/capture and upstream request construction linked by `${variable}` names, with cross-location and cross-method mapping.
- Four operating modes per rule: `normal` (cache + upstream), `passthrough` (always refresh from upstream), `intercept` (cache-only + fallback), and `mock` (local generation without upstream).
- Mock.js-style template engine with 30+ built-in placeholders, conditional scenarios, and per-rule cache policy.
- Stateful SQLite CRUD datasets with `auto_crud` endpoints, pagination/filtering/sorting, field validation, unique constraints, derived fields, and batch operations.
- Editable cache entries (text/JSON/numeric, binary replacement, SSE event editing) with multiple response variants, drag-to-reorder playback priority, batch deletion by key, and clone-with-new-variables.
- SSE event recording/replay and WebSocket passthrough recording with deterministic local replay by conversation group.
- Universal CORS support for proxy routes, including credentials and private network preflight.
- AI integration: embedded `/admin/ai.md` guide, 7 scenario prompt templates, declarative `POST /admin/api/ai/apply`, and a built-in MCP Server (Streamable HTTP `/admin/mcp` and stdio `-mcp`).
- Multi-SQLite storage with per-group cache database binding and four-phase idempotent online migration with resume support.
- `redirect.pack` import/export, request logs with cache statuses, and 10 built-in sample rules under `/redirect/mock`.
- Bilingual Chinese/English admin UI with a top-right language switcher.
- Windows helper scripts, bundled demo upstream, and CI checks (`gofmt`, `go vet`, `go test`, `go build`).

[Unreleased]: https://github.com/SunIBAS/MockServer/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/SunIBAS/MockServer/releases/tag/v0.1.0
