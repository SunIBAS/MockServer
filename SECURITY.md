# Security Policy

## Supported Versions

Mock Server is under active development. Security fixes are applied to the latest
`master` branch and the most recent release tag.

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

Instead, use GitHub's private vulnerability reporting:

1. Go to the [Security Advisories](https://github.com/SunIBAS/MockServer/security/advisories/new) page.
2. Submit a private report with:
   - affected version or commit,
   - environment (OS, listen address, whether an admin token is configured),
   - reproduction steps or proof of concept,
   - potential impact and suggested fix (if any).

You can expect an initial response within a few days. Please allow time for a fix
and release before publicly disclosing the issue.

## Scope & Deployment Notes

Mock Server is designed primarily as a local development tool:

- By default it listens on `127.0.0.1:8080` with **no authentication** on
  `/admin/api/*` and `/admin/mcp`.
- **Always set `MOCK_ADMIN_TOKEN`** (or `-admin-token`) before exposing the
  service to a LAN or any untrusted network.
- Admin write APIs enforce same-origin checks for browser requests, but this is
  not a replacement for network isolation and authentication.
- Response bodies, request logs, and cache entries are stored in plain SQLite
  files. Do not use the service for sensitive production data.
- Reports about the intended local-development defaults (e.g. open access
  without a token on localhost) are generally out of scope unless they bypass
  documented protections.
