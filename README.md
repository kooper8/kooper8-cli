# kooper8 CLI

[![CI](https://github.com/kooper8/kooper8-cli/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/kooper8/kooper8-cli/actions/workflows/ci.yml)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Docs](https://img.shields.io/badge/docs-kooper8.dev-0a7d5a)](https://kooper8.dev/docs#integrations)

Operate your Kubernetes clusters through [kooper8](https://kooper8.dev) from the command line, or from an AI assistant over MCP. The CLI talks only to the kooper8 API, with your token and role, and every change is a plan that goes through your guardrails and approvals.

**[Read the CLI and MCP docs →](https://kooper8.dev/docs#integrations)**

## Install

macOS and Linux:

```bash
curl -fsSL https://kooper8.dev/install.sh | sh
```

Homebrew:

```bash
brew install kooper8/tap/kooper8
```

Windows, in PowerShell:

```powershell
irm https://kooper8.dev/install.ps1 | iex
```

The scripts ([install.sh](scripts/install.sh), [install.ps1](scripts/install.ps1)) check the download against the release's `SHA256SUMS`. They need no administrator rights: the binary goes in `~/.local/bin`, or `%LOCALAPPDATA%\Programs\kooper8` on Windows. These environment variables change what they do:

| Variable | Meaning |
| --- | --- |
| `KOOPER8_VERSION` | A version to install, e.g. `v0.1.0`. Default: the latest release |
| `KOOPER8_INSTALL_DIR` | Where to put the binary |
| `KOOPER8_DOWNLOAD_URL` | A mirror directory with the archives and `SHA256SUMS`. Needs `KOOPER8_VERSION` |

Set them for the shell that runs the script: `curl -fsSL https://kooper8.dev/install.sh | KOOPER8_VERSION=v0.1.0 sh`.

**Upgrade:** run the script again, or `brew upgrade kooper8`. **Uninstall:** delete the binary, or `brew uninstall kooper8`.

You can also download an archive from [Releases](https://github.com/kooper8/kooper8-cli/releases). The binaries are not notarized by Apple, so macOS may block one downloaded in a browser; the script and Homebrew avoid that. With Go, `go install github.com/kooper8/kooper8-cli/cmd/kooper8@latest` works too.

## Use

Create an API token in the [console](https://console.kooper8.dev), then:

```bash
kooper8 login --url https://console.kooper8.dev/api   # reads the token from stdin or KOOPER8_TOKEN
kooper8 clusters
kooper8 logs prod-eu-1 shop/web-7d9f --tail 200
kooper8 investigate prod-eu-1 "why is checkout returning 502s?"
kooper8 propose prod-eu-1 scale_deployment shop/web replicas=4 --reason "peak traffic"
```

`kooper8 help` lists every command, and each one takes `-o json`. `KOOPER8_URL`, `KOOPER8_TOKEN` and `KOOPER8_TENANT` override the saved login; `KOOPER8_CONFIG` changes where it is saved.

## MCP

`kooper8 mcp` serves the same tools over stdio. Add it to your MCP client:

```json
{ "mcpServers": { "kooper8": { "command": "kooper8", "args": ["mcp"] } } }
```

An assistant can read, investigate and propose changes. It can run a plan only after a person approves it, and it has no tool to approve one. Give it its own agent token (`ko8g_`, from the console's **Agents** page) rather than yours, so its access is scoped and its actions are audited under its own name.

## Verify a download

`SHA256SUMS` in each release is signed with cosign by this repository's release workflow:

```bash
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp '^https://github.com/kooper8/kooper8-cli/.github/workflows/release.yml@refs/tags/v.+$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c SHA256SUMS      # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
```

## Develop

```bash
go vet ./... && go test ./...
go build -o kooper8 ./cmd/kooper8
```

Pushing a tag `vX.Y.Z` publishes a release. `VERSION=vX.Y.Z scripts/release.sh` builds the same archives locally into `dist/`, and `VERSION=vX.Y.Z scripts/test-install.sh` tests the installer on them. `kooper8.dev/install.sh` and `install.ps1` serve the scripts from `main`, so changes to them are live once merged.

## License

[Apache-2.0](LICENSE)
