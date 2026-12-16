# Contributing to Mock Server

Thanks for your interest in improving Mock Server! Contributions of all sizes are welcome — bug reports, documentation fixes, tests, and features. Issues and pull requests can be written in English or Chinese.

## Ways to contribute

- **Report a bug**: open an issue using the Bug report template. Include your OS, version/commit, minimal rule configuration, request, and expected/actual behavior.
- **Request a feature**: use the Feature request template and describe the use case behind it.
- **Report a vulnerability**: follow [SECURITY.md](SECURITY.md) instead of opening a public issue.
- **Improve docs**: fixes to `README.md`, `README.en.md`, `web/ai.md`, or the built-in Help page are very welcome.

## Development setup

Requirements:

- Go 1.26+ (see `go.mod`)
- No Node.js or npm is needed; the Vue 3 admin UI uses a global build and is embedded via `//go:embed web`.

Clone and run:

```bash
git clone https://github.com/SunIBAS/MockServer.git
cd MockServer
go run .
```

Admin UI: <http://127.0.0.1:8080/admin/> · AI guide: <http://127.0.0.1:8080/admin/ai.md>

> The first launch writes sample data to `data/`. Pass `-db` to point at a temporary SQLite file if you want an isolated workspace:
> `go run . -db /tmp/mock-server-dev/system.db`

## Before opening a pull request

Run the same checks as CI:

```bash
gofmt -l .        # must be empty; run gofmt -w . if needed
go vet ./...
go test ./...
go build ./...
```

Notes:

- Keep changes focused and minimal; avoid unrelated refactors.
- Follow the existing Go and JavaScript style.
- **Admin UI (`web/`)**: there is no dev server or build step. After editing files under `web/`, rebuild (`go build -o bin/mock_server.exe .` on Windows or `go build -o bin/mock_server .` elsewhere) to embed the new assets. All user-facing strings must support both Chinese and English (`web/js/i18n.js` + `web/js/i18n.en.js`).
- **Interfaces, rule semantics, cache behavior, or docs**: keep `README.md`, `README.en.md`, the built-in Help page (`web/js/views/HelpView.js`), and the actual behavior in sync.
- Add or update Go tests for behavior changes.
- Do not commit `bin/`, `data/`, `logs/`, secrets, or temporary files — they are ignored by `.gitignore`.
- See [AGENTS.md](AGENTS.md) for additional coding conventions used in this repository.

## Pull request process

1. Fork the repository and create a branch from `master`.
2. Make your change, with tests and documentation where relevant.
3. Run the checks above and fill in the PR template.
4. Link the related issue. Screenshots or short recordings help for UI changes.
5. A maintainer will review the PR; CI must pass before merging.

## Commit messages

Short, clear messages are preferred. Chinese or English is fine (e.g. `fix: ...`, `feat: ...`, or a concise Chinese summary). Keep one logical change per commit when practical.

## Code of Conduct

By participating, you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md).
