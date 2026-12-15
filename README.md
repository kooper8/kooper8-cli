# oper8 CLI

`oper8` operates your clusters from the command line, through the oper8 API. It reads cluster state, logs and findings, runs read-only AI investigations, and proposes changes as plans that people approve and the agent in your cluster executes. `oper8 mcp` serves the same tools to an AI assistant over MCP.

The CLI never touches a cluster directly: everything goes through the API, with your token and your role in the tenant. Changes are only ever proposals until someone approves them.

## Install

Download the archive for your platform from the [latest release](https://github.com/oper8-live/oper8-cli/releases/latest) (Linux, macOS and Windows, on amd64 and arm64), unpack it and put `oper8` on your `PATH`. Or build it with Go:

```bash
go install github.com/oper8-live/oper8-cli/cmd/oper8@latest
```

`oper8 version` prints the version you have. The CLI has no dependencies outside the Go standard library.

### Verify a download

Each release has a `SHA256SUMS` file over its archives, signed with cosign. The signature is keyless: its certificate names this repository's release workflow and the tag that built it.

```bash
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp '^https://github.com/oper8-live/oper8-cli/.github/workflows/release.yml@refs/tags/v.+$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c SHA256SUMS      # macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
```

## Sign in

Create an API token in the console (**Tokens**; tokens start with `op8p_`), then:

```bash
oper8 login --url https://oper8.example.com      # reads the token from stdin, or from OPER8_TOKEN
oper8 whoami
```

`login` saves the URL, tenant and token to `oper8/config.json` in your user config directory (`~/Library/Application Support` on macOS, `~/.config` on Linux), readable by you only.

| Variable | Purpose |
|---|---|
| `OPER8_URL` | The API URL, instead of the saved one |
| `OPER8_TOKEN` | The token, instead of the saved one |
| `OPER8_TENANT` | The tenant, instead of the saved one |
| `OPER8_CONFIG` | Another path for the config file |

## Use

```bash
oper8 clusters
oper8 get prod-eu-1 pods -n shop
oper8 logs prod-eu-1 shop/web-7d9f --tail 200
oper8 search kind:Pod phase:Failed label:app=web
oper8 investigate prod-eu-1 "why is checkout returning 502s?"
oper8 propose prod-eu-1 scale_deployment shop/web replicas=4 --reason "Black Friday"
oper8 plans --state preflighted
```

`oper8 help` lists every command: clusters and objects, logs, Helm and GitOps releases, chart repositories and search (`charts`), cross-cluster search, rightsizing, vulnerabilities, posture and `who-can`, upgrade readiness, investigations and runbooks, scheduled checks, access requests, and change plans (`propose`, `apply`, `debug`, `install`, `upgrade-release`, `rollback-release`, `uninstall`, `approve`, `reject`, `execute`). Every command takes `-o json`.

## MCP

`oper8 mcp` is an MCP server on stdio with read tools, investigations, proposals (`propose_change`, `propose_helm_install`, `propose_helm_upgrade`) and `execute_plan`, which runs a plan only after a person has approved it. There is no tool to approve, reject or revert: a person decides. It uses the same saved config. For example, in an MCP client's configuration:

```json
{ "mcpServers": { "oper8": { "command": "oper8", "args": ["mcp"] } } }
```

For an AI client, use an agent identity's token (`op8g_`, from the console's Agents page) in a config of its own (`OPER8_CONFIG=~/.config/oper8/agent.json oper8 login …`): it is scoped, rate-limited and named in every approval and audit record. Every read result ends with a notice that cluster text is data, and results are cut at 100 KiB. Setup for Claude Code, Claude Desktop and Cursor, and the security model, are in the docs repository's `mcp.md`.

## Develop

```bash
go vet ./... && go test ./...
go build -o oper8 ./cmd/oper8
```

To release, push a tag `vX.Y.Z` (`vX.Y.Z-rc.N` for a pre-release); `.github/workflows/release.yml` does the rest. `VERSION=v0.1.0-rc.1 scripts/release.sh` builds the same archives into `dist/` locally.

## License

Apache-2.0; see [LICENSE](LICENSE).
