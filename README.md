# oper8 CLI

[![CI](https://github.com/oper8-live/oper8-cli/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/oper8-live/oper8-cli/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Docs](https://img.shields.io/badge/docs-oper8.live-0a7d5a)](https://oper8.live/docs#integrations)

Operate your Kubernetes clusters through [oper8](https://oper8.live) from the command line, or from an AI assistant over MCP. The CLI talks only to the oper8 API, with your token and role, and every change is a plan that goes through your guardrails and approvals.

**[Read the CLI and MCP docs →](https://oper8.live/docs#integrations)**

## Install

Download a binary for Linux, macOS or Windows from [Releases](https://github.com/oper8-live/oper8-cli/releases), or build it with Go:

```bash
go install github.com/oper8-live/oper8-cli/cmd/oper8@latest
```

## Use

Create an API token in the [console](https://console.oper8.live), then:

```bash
oper8 login --url https://console.oper8.live/api   # reads the token from stdin or OPER8_TOKEN
oper8 clusters
oper8 logs prod-eu-1 shop/web-7d9f --tail 200
oper8 investigate prod-eu-1 "why is checkout returning 502s?"
oper8 propose prod-eu-1 scale_deployment shop/web replicas=4 --reason "peak traffic"
```

`oper8 help` lists every command, and each one takes `-o json`. `OPER8_URL`, `OPER8_TOKEN` and `OPER8_TENANT` override the saved login; `OPER8_CONFIG` changes where it is saved.

## MCP

`oper8 mcp` serves the same tools over stdio. Add it to your MCP client:

```json
{ "mcpServers": { "oper8": { "command": "oper8", "args": ["mcp"] } } }
```

An assistant can read, investigate and propose changes. It can run a plan only after a person approves it, and it has no tool to approve one. Give it its own agent token (`op8g_`, from the console's **Agents** page) rather than yours, so its access is scoped and its actions are audited under its own name.

## Verify a download

`SHA256SUMS` in each release is signed with cosign by this repository's release workflow:

```bash
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp '^https://github.com/oper8-live/oper8-cli/.github/workflows/release.yml@refs/tags/v.+$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c SHA256SUMS      # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
```

## Develop

```bash
go vet ./... && go test ./...
go build -o oper8 ./cmd/oper8
```

Pushing a tag `vX.Y.Z` publishes a release. `VERSION=vX.Y.Z scripts/release.sh` builds the same archives locally into `dist/`.

## License

[Apache-2.0](LICENSE)
