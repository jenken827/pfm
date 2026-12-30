English | [简体中文](README.md)

# PFM

**The PFM (Personal File Manager) server**: a single self-contained Go binary, pure REST/JSON, responsible for virtual directories, storage scheduling, accounts and permissions. The frontend lives in a separate repository [pfm-frontend](https://github.com/jenken827/pfm-frontend) (the Flutter client "CloudDock", Android / iOS / HarmonyOS NEXT (OHOS) / Windows / macOS / Linux).

Using it in a browser requires no client installation: the server ships a built-in Web UI (vanilla HTML/CSS/JS, embedded into the binary with `//go:embed`, no build step), released together with the backend.

## Positioning: a personal file management application

PFM is not a simple cloud-drive aggregator, but a **personal file management application**: directories, tags, version history, the recycle bin, permissions and sharing are all maintained by PFM itself, and cloud drives are merely one of the storage media that hold bytes. PFM does not integrate with cloud-drive ecosystems and does not operate files through cloud-drive clients, so actions such as move, rename and share performed in a cloud-drive client are not reflected in PFM's directory tree.

But this does not mean PFM and cloud-drive clients are an either/or choice; the two can coexist: cloud-drive clients can keep being used to access and share public resources, while PFM focuses on managing personal private files.

## Concept: storage providers

A "storage provider" is where file bytes are actually stored: local disks, S3 / object storage, cloud drives — anything that can hold bytes. PFM maintains the directory tree and file metadata itself; providers are only responsible for holding bytes, and every feature below builds on this separation.

## Features

**Virtual directories and files**

- The directory tree, file names, tags, version history and recycle bin are maintained in server metadata and are independent of the directory structure inside providers
- Listing / moving / copying / renaming / trashing only changes metadata and does not call providers' official APIs, naturally avoiding their rate limits
- One piece of content can have multiple replicas spread across multiple providers; adding replicas or switching providers does not touch directories or metadata
- Content is deduplicated by BLAKE3, so a hit means instant upload; chunked upload + resumable transfer
- Folder-level encryption (for cloud-drive drivers that support it; the `local` driver is always plaintext)
- Direct-link downloads: clients fetch the link issued by the provider directly; falls back to server-side proxying automatically when conditions are not met
- Thumbnails, previews for images / videos / text / documents; search by file name and tag; configurable version history limit
- Share links: expiry, access-count limit, signature verification, revocable at any time
- Users are isolated by ownership; admin privileges apply only to management features and cannot operate on other users' files

**Storage providers**

- Plugin-based drivers: they run out of process with the same privileges as the host; the core only bundles the `local` driver, and cloud-drive drivers are distributed as plugins
- Three kinds of plugins: storage driver `driver`, offline-download backend `downloader`, MCP tool `tool`; installing / removing / rolling back does not require restarting the service
- Administrators assign each user the available providers as an upper bound; users choose among them when creating a directory, subdirectories inherit from their parent, and the final result is the intersection
- Uploads are automatically distributed to target providers according to directory bindings: one upload, with each replica taken as needed
- Read sources can be prioritized per directory (inherited along the ancestor chain when unset, finally falling back to the global order); on read failure the next candidate is used automatically

**Access methods**

- Flutter client (separate repository `pfm-frontend`): Android / iOS / HarmonyOS NEXT (OHOS) / Windows / macOS / Linux
- Built-in Web UI: manage files, users, storage sources, shares, offline downloads, MCP tokens and WebDAV accounts in the browser
- WebDAV: mount as a network drive; reads and writes go through the same virtual directory
- MCP server: AI clients can list directories, read files and get download links; enable writes on demand
- Application integration: other in-house applications connect through Authentik account authorization, use app credentials + `/api/app` + Go SDK to store attachments, sharing the same physical replica with album backups

**Operations**

- Single binary + config file + data directory; how to keep it running (systemd / containers / process manager) is up to the deployer
- SQLite (pure Go, default) / PostgreSQL / MySQL
- Per-user space quota, directory isolation
- Offline downloads: HTTP / magnet / torrent; task status is reconciled every 5 seconds
- Server-side directory backup: scheduled (cron) + Watch incremental, backing up host directories into the virtual directory
- Client backup: albums, contacts, SMS, call logs, device directories (the first HarmonyOS NEXT release only supports image album backup)
- Application integration: per-credential rate limiting + audit logs (the audit table can be cleaned on a schedule)
- Account system: Authentik / OIDC or local account login, with HS256 JWTs issued by the server; separate WebDAV accounts; MCP and application integration each have their own tokens

## Tech stack

- **Backend**: Go 1.26+, `net/http` + REST/JSON (proto only defines data structures, using proto3 JSON); GORM + SQLite / PostgreSQL / MySQL; drivers describe their own configuration through metadata, and frontend forms are rendered automatically from it.
- **Client**: separate repository `pfm-frontend`, Flutter + `flutter_bloc` / `go_router` / `Dio`, sharing the `pfm-proto` Dart package with the backend.
- **Contracts**: `pfm-proto` (data structures + GORM entities + Dart package) and `pfm-plugin-sdk` (plugin ABI) are separate repositories, depended on by tag; the host generates no code, and `go build` needs only Go itself.

## Core design points

- **Metadata and bytes separated**: directories, file names, tags and version history live in server metadata; providers only store bytes. Listing / moving / renaming are therefore pure database operations — fast, and without consuming provider quota.
- **Storage targets are derivable**: directory binding ⊆ admin-assigned set; subdirectories inherit from their parent before taking the intersection; one upload is distributed according to bindings, and missing replicas can be added later without re-uploading.
- **Ownership and permissions**: files are isolated by owner; admins only gain management features and cannot read or write other users' files.

## Architecture

```mermaid
flowchart TB
    Client["Client<br/>Flutter App / Web UI"]

    subgraph Core["PFM Server"]
        direction TB
        API["Business API layer"]
        Meta[("Metadata<br/>Virtual directory tree")]
        Engine["Storage scheduling<br/>Driver abstraction layer"]
        API <--> Meta
        API --> Engine
    end

    subgraph Providers["Storage providers (any mount)"]
        direction LR
        Local["Local disk"]
        S3["S3 / object storage"]
        Cloud["Cloud drive<br/>Built-in driver or plugin"]
    end

    Client <-->|"REST + streaming"| API
    Engine <-->|"Moves bytes only"| Local
    Engine <--> S3
    Engine <--> Cloud
```

- The client only talks to the server; the directory tree it sees comes from local metadata and is independent of the directory structure inside storage providers.
- Storage providers are just "places to hold bytes"; whether it is a local disk, an S3 bucket or a cloud drive, the interface exposed upward is the same.
- Move / rename / copy / list only change metadata; bytes pass through drivers only when uploading and reading.
- Therefore switching providers, adding replicas, or keeping multiple replicas of one piece of content does not affect virtual directories or metadata.

## Repository structure

```text
.
├── api/                # REST business handlers
├── server/             # HTTP server, routing table, middleware, WebDAV, built-in Web UI
├── internal/
│   ├── service/        # Business orchestration
│   ├── db/             # Data access layer
│   ├── storage/        # Upload scheduling, provider resolution, replica maintenance
│   └── ...             # auth / config / download / thumbnail / backup / mcp
├── driver/             # Built-in storage drivers (local only); orm/ holds host-side entity conversions
├── cmd/                # cobra subcommands: server / user / plugin / cleanup-* etc.
├── pkg/                # Shared libraries
├── config.example.yaml # Configuration example
└── dev.sh              # Unified entry for build / run / test (code generation lives in the contract repos)
```

## Development

### Development environment

| Component | Requirement | Purpose |
|------|------|------|
| Go | 1.26+ | Backend compilation and tests |
| pfm-plugin-sdk | See the note below | Plugin ABI and driver value types; the only contract shared by host and plugins |
| pfm-proto | See the note below | Application-side protobuf: Go data structures + GORM entities + Dart package (all checked in; usable right after build) |
| Node.js | Just able to run `node --test` | Web UI tests (optional) |
| golangci-lint | Any recent version | Code linting (optional) |
| Flutter / Dart | Flutter 3.47+ (Dart `^3.13.0`) | Only needed for the client repository `pfm-frontend` |
| Flutter OHOS + HarmonyOS SDK/CLT | Optional | Only needed when building the HarmonyOS NEXT client (HAP, 5.x / API 17+) |
| Rust + Android NDK / OHOS Rust target | Optional | Native BLAKE3 acceleration on the client (Android / HarmonyOS NEXT, built in `pfm-frontend`) |
| PostgreSQL / MySQL | Optional | The default SQLite is a pure Go implementation and needs no extra installation |

The host **generates no code**: `.proto`, Go structures, GORM entities and Dart packages are all generated and checked in inside the `pfm-proto` repository.
So `go build` needs only Go itself — no buf / protoc toolchain; those are needed only to change proto, and then you use `./dev.sh proto` inside `pfm-proto`.

### Getting started

The contracts and client live in separate repositories; the host depends on them by tag (`require` in `go.mod`, fetched automatically by `go build`; you do **not** need to clone the repos alongside first):

| Repository | Contents |
|---|---|
| [`pfm-plugin-sdk`](https://github.com/jenken827/pfm-plugin-sdk) | Plugin ABI, driver value types, plugin runtime |
| [`pfm-proto`](https://github.com/jenken827/pfm-proto) | Application-side protobuf (Go data structures + GORM entities + Dart package `pfm_proto`) |
| [`pfm-frontend`](https://github.com/jenken827/pfm-frontend) | Flutter client (only needed if you work on the client) |

When changing both contract repositories at once, combine the directories with a workspace (`go.work` is not checked in):

```bash
go work init . ../pfm-plugin-sdk ../pfm-proto
```

```bash
git clone <repo> && cd pfm
cp config.example.yaml data/config.yaml # adjust db / server_url / sign_token as needed
bash dev.sh build                       # build to ./pfm
./pfm -d ./data user add <username>      # local auth has no signup entry; users must be created manually; with OIDC enabled, accounts can be auto-created
./pfm server -d ./data                  # start the service; health check at /health
```

If you would rather not build it yourself, [Releases](https://github.com/jenken827/pfm/releases) has prebuilt binaries:

| Platform | File |
|---|---|
| Linux x86_64 | `pfm_<version>_<date>-<commit>_linux-amd64.tar.gz` |
| Windows x64 | `pfm_<version>_<date>-<commit>_windows-amd64.zip` |

Extracting gives you `pfm` (of the same name; `pfm.exe` on Windows), `config.example.yaml` and `LICENSE`; run `./pfm version` to check the version; `checksums.txt` holds the SHA-256 of each package. To package it yourself, use `bash scripts/package.sh --version <version> --goos linux|windows`.

The client is in the separate repository [`pfm-frontend`](https://github.com/jenken827/pfm-frontend) (Flutter); use its `dev.sh`:

```bash
cd ../pfm-frontend
bash dev.sh get                     # fetch dependencies (puro flutter pub get)
bash dev.sh build_runner            # route / serialization code generation
bash dev.sh run windows             # run (device name optional, e.g. android / chrome)
bash dev.sh build android           # build APK; artifacts are saved to release/
bash dev.sh build ohos              # build HarmonyOS NEXT HAP (requires the OHOS Flutter and HarmonyOS SDK)
```

On the login page, enter the server address and sign in with the local account created above, or via an Authentik account. For HarmonyOS NEXT build and signing and for platform differences, see the README in `pfm-frontend`. Common backend tasks (`build` / `run` / `test` / `test-web` / `lint` / `clean` / `proto`, etc.) are all dispatched by `bash dev.sh`; `bash dev.sh help` shows them all.

The build artifact is a single self-contained Go binary; how to keep it running (systemd, containers, process manager, ...) is up to the deployer. The config file is read from `<DataDir>/config.yaml` by default, or specified with `-c`. Changes to `server/webui/` take effect only after rebuilding with `bash dev.sh build`.

### Pre-commit checks

`scripts/check.sh` and CI (`ci.yml`) run the same set of checks: gofmt, `go vet`, `go build`, `go test`, and Web UI tests.

```bash
bash scripts/check.sh                # full run
bash scripts/check.sh --fast         # format / vet / compile only

git config core.hooksPath .githooks  # optional: install as a pre-push hook to run automatically before pushing
```

After installing the hook, skip it temporarily with `SKIP_CHECK=1 git push`.

## How to develop a driver

A driver is only responsible for "how bytes go in and come out"; the directory tree, move, rename, recycle bin, instant-upload detection, replica scheduling, permissions and encryption orchestration are all done in the core. So integrating a cloud drive usually uses only a few classes of its official API: upload, download (or obtaining a direct link), plus directory listing if addressing by directory is needed.

1. **Declare metadata**: fill in `native.DriverInfo` (identity `driver_id`, display name, icon, config form fields, capability list). The frontend's "Add storage source" form is rendered automatically from this; no frontend changes needed.
2. **Implement the required interfaces** `types.StorageDriver`: `GetType` / `GetName` / `GetConfig` / `GetProviderConfig`, plus the two content-plane capabilities —
   - `Upload`: write the plaintext source file to the provider, returning `[]FileRef` (chunking of large files is left to the driver);
   - `Open`: open a byte stream by `FileRef`, supporting offset trimming for resumable transfer and Range playback.
   Which physical directory under the provider the data lands in is also up to the driver: `types.AllocateUploadDir` together with `DirBackend` provides "year / month / numeric subdirectory" sharding; providers that address by ID can just use their own IDs.
3. **Implement optional capabilities on demand** (implementing one takes effect immediately; not implementing it does not affect basic use):

   | Capability | Interface | Effect |
   |------|------|------|
   | Direct link | `types.DirectLinker` | Clients fetch bytes directly from the provider, saving server bandwidth; when conditions are not met the core automatically falls back to proxied downloads |
   | Remote listing | `types.RemoteLister` | `cleanup-storage-orphans` reverse-cleans orphan files on the storage side |
   | Batch delete | `types.BatchDeleter` | Bulk-clean remote objects when deleting / emptying the recycle bin |
   | Config write-back | `types.ConfigPersisterSetter` | Write refreshed tokens back to provider config |

4. **Register**: call `types.RegisterStorageDriverWithMetadata(ctor, metadata)` in `init()`; built-in drivers take effect with a single import line in `driver/driver.go`.
5. **To distribute separately, package it as a driver plugin**: add a `plugin.json` (`kind: "driver"` + `driver_id` + `exec` + `abi_version`), and in `main` write `func main() { sdk.MustServe("<driver_id>") }`; after the host enables `plugin.enabled`, it calls the same driver through loopback RPC. Plugins run with the same privileges as the host, so only install binaries from trusted sources. Installing / removing / rolling back plugins does not require restarting the service: `pfm plugin install` sends `SIGHUP` to the running instance, which rescans the plugin directory and rebuilds affected providers (the manual equivalents are `pfm plugin reload` or `kill -HUP <pid>`).

Boundary: driver packages may only depend on the plugin SDK (`github.com/jenken827/pfm-plugin-sdk`'s `driver/types`, `driver/cryptostream`, `pkg/crypt`, `plugin/sdk`, `proto/gen/abi`, `proto/gen/plugin`) and shared libraries. **Do not import any package of the host module** (`internal/*`, the host's logging and config packages), and **do not** import `github.com/jenken827/pfm-proto` — that is the application-side contract between backend and frontend, while plugins only need the SDK's ABI types. Plugins are separate processes and separate releases; once they depend on host internals, the two repositories are tied together again.

## Other plugin types

The `kind` in `plugin.json` determines how the host uses it; there are currently three:

| kind | Identity field | Effect |
|------|----------|------|
| `driver` | `driver_id` | Storage driver; overrides a built-in driver with the same id |
| `downloader` | `downloader_id` | Offline-download backend (submit task / query progress / cancel) |
| `tool` | `tool_id` | Adds tools for MCP clients (tool name `<tool_id>.<name>`) |

Plugins of type `downloader` integrate the actual downloaders (aria2, qBittorrent ...); see `pfm-plugin-downloader-aria2` for a sample implementation. Plugins of type `tool` only provide tools and execution logic; the MCP protocol layer, authentication, scopes and auditing are all in the core (see the "MCP Service" section). Download artifacts land on the **host machine**; the ingestion steps — computing BLAKE3, creating file records, distributing to storage providers — are still done by the core; plugins never touch the database.

```yaml
plugin:
  enabled: true
  dir: plugins

downloader:
  plugin: aria2        # which downloader_id to use; leave empty to disable offline downloads
  options:             # passed to the plugin as-is (interpreted by the plugin)
    endpoint: http://127.0.0.1:6800/jsonrpc
    token: ""
    timeout: "30"
```

The host does not subscribe to downloader pushes: it reconciles task status every 5 seconds (`internal/download/reconcile.go`), so changes such as downloader restarts, pauses and file-selection changes converge within at most 5 seconds.

## MCP service (AI client access)

pfm can act as an MCP (Model Context Protocol) server, exposing the virtual file tree to AI clients: list directories, search, read text / images, get download links, and optionally enable creating directories / writing / moving / renaming / trashing / sharing.

- **Form**: `POST /mcp` (same port as the main service), Streamable HTTP + JSON-RPC; supports both the latest stateless protocol and older versions with an `initialize` handshake; clients negotiate according to their capabilities.
- **Disabled by default**: when `mcp.enabled` is off, even the route is not registered.
- **Credentials**: tokens in the `mcp_tokens` table; can be limited to read / write and visible root directories, can be set to expire, and can be revoked at any time; only a sha256 is stored in the database, and the plaintext is printed only once at creation. Tokens **only work for `/mcp`** and cannot be used to call REST; login JWTs also work (for local debugging).

```bash
bash dev.sh build
./pfm -d data mcp token create --user alice --name laptop [--read=false] [--write] [--root <folder ID>] [--days 90]
./pfm -d data mcp token list
./pfm -d data mcp token revoke <id>
./pfm -d data mcp tools          # which tools are currently registered (including their source)
```

Client side (clients that support HTTP can just fill in the URL; clients that only support stdio forward with `npx mcp-remote`):

```jsonc
{
  "mcpServers": {
    "pfm": {
      "url": "http://127.0.0.1:10999/mcp",
      "headers": { "Authorization": "Bearer pfm_mcp_..." }
    }
  }
}
```

Clients that only support stdio (most desktop clients) can forward through the built-in bridge, without installing the npx forwarder:

```jsonc
{
  "mcpServers": {
    "pfm": {
      "command": "/path/to/pfm",
      "args": ["-d", "<data>", "mcp", "stdio"],
      "env": { "PFM_MCP_TOKEN": "pfm_mcp_..." }
    }
  }
}
```

`pfm mcp stdio` reads JSON-RPC from stdin, forwards to `/mcp`, and writes responses back to stdout (diagnostics go to stderr).
By default it connects to the **local listen address** (the external address is often a domain / reverse proxy / an unedited example value, and picking it wrong silently connects elsewhere); use `--url` to connect to a remote one.

The Web UI also has an "MCP tokens" page (`#/mcp`): issue / view / revoke, and after creation it directly provides a paste-ready client configuration.

Read-only tools: `list_files` / `stat_file` / `search_files` / `recent_files` / `trash_list` / `read_text` / `read_image` / `download_link` / `share_links_list` / `providers_list`.

Write tools (they appear in the tool list only when **both** `mcp.allow_write` and the token's `--write` are enabled): `create_folder` / `write_text_file` / `rename_file` / `move_file` / `delete_file` / `restore_file` / `update_tags` / `create_share_link` / `cancel_share_link` / `create_offline_download` / `sync_file_providers`.

Boundaries and constraints:

- All tools go only through `internal/service`, the same path as REST — ownership isolation, instant upload, storage distribution and recycle-bin semantics are fully consistent.
- Delete only moves to the recycle bin; irreversible operations such as `empty_trash` / `delete_permanently` are not exposed.
- `read_text` has a byte limit (`mcp.max_read_bytes`, default 256KB); images use thumbnail tiers; large files only get a 12-hour single-file download link.
- When a token is scoped to a root directory, `/` from the token's perspective is that directory, so path resolution naturally cannot escape it; `..` is always rejected.
- Each call records one audit log line (tool / user / token id / duration / path-like parameters); contents and credentials are not logged.
- Tools are extensible: `kind=tool` plugins provide extra tools, named `<tool_id>.<name>` in MCP; protocol version negotiation, authentication, scopes and auditing are still handled centrally by the core, and when a plugin needs file bytes it uses a host callback (the credential is issued temporarily for that call and expires in 5 minutes).

## Application integration (file backend for other in-house apps)

Besides humans and AI clients, PFM can also serve as a file backend for **in-house business applications**: an app hands attachment bytes to PFM and keeps only `file_id` and metadata, so the same image in "bookkeeping receipts" and "album backups" occupies only one physical copy (content is deduplicated by BLAKE3; on deletion, hash reference counting skips replicas still referenced by other records).

Credentials are a third kind of long-lived credential **separate from account-level ones** (alongside WebDAV accounts and MCP tokens), deliberately kept minimal:

- Self-service authorization: the app server first registers `request_id`/`poll_secret` with PFM; the user opens `/connect/homekeeper?request_id=...` in a browser, signs in through Authentik / OIDC (falling back to a local account when OIDC is not enabled), and confirms the prefix directory; PFM then creates a credential as the current user. The app server polls with `poll_secret`, and the plaintext can only be claimed within 10 minutes. Homekeeper's "Settings → PFM storage" uses this path; ordinary users do not need an admin to sign on their behalf;
- You can also view / revoke credentials under your own account in the CloudDock client under "Settings → App credentials";
- Command-line form: `pfm app-credential create --user <username> --client homekeeper --root <directory ID> --scopes read,write,delete,ticket`;
- `pfm app-credential list [--user <username>]` lists credentials and shows each credential's **root directory** (relative to the user root, e.g. `/homekeeper`); the `create` stderr summary also prints the root's file_id;
- The token plaintext looks like `pfm_app_…`; only a sha256 is stored in the database, and the plaintext is printed only once; revoking = deleting the row, taking effect immediately;
- A credential is bound to **a subtree**: `/` from the app's perspective is the `--root` directory, and anything outside is rejected as "not found";
- There are only four scopes: `read` / `write` / `delete` / `ticket`, all empty by default; no sharing, no admin, no offline downloads;
- App APIs live under `/api/app/**`, a separate route whitelist; paths such as `/api/admin/**`, token management and WebDAV accounts are **not registered** on that side;
- Each call asynchronously writes one audit line (`app_access_logs`: credential / path / status code / bytes / duration / source IP); rate limiting is per credential (default burst 600, about 50 rps), and exceeding it returns `RATE_LIMIT_EXCEEDED`;
- The audit table is not cleaned automatically: `pfm app-audit prune --days 90 [--dry-run]` is left to a scheduled task.

Integration uses the Go SDK from the same repository (`github.com/jenken827/pfm-proto/client`):

```go
c, _ := client.New(client.Config{BaseURL: pfmURL, Token: pfmToken})
dir, _ := c.EnsureDir(ctx, "homekeeper/2026/10")
up, _ := c.UploadBytes(ctx, dir, "a.jpg", data)   // zero bytes when instant upload hits
body, meta, _ := c.Content(ctx, up.GetFileId(), client.ContentOptions{Thumb: "large"})
```

The default is **proxy** mode: the app frontend always gets a stable URL under the app's own domain, and the app server carries credentials to fetch bytes from PFM and forward them — PFM need not be exposed to the public internet, and app credentials never enter the browser. When direct connections are needed, use `c.Ticket(...)` to exchange for a short-lived single-file ticket.

## Example configuration

See `config.example.yaml` at the repository root for the full set of fields; only the items you must decide yourself are listed here:

```yaml
schema:
  port: 10999

server_url: http://127.0.0.1:10999   # external address, used to generate public share links
sign_token: replace-with-a-stable-random-string   # changing it invalidates old share links

db:
  type: sqlite3                      # PostgreSQL / MySQL are also supported
  name: data.db

auth:
  local:
    jwt_secret: ""                   # if empty, auto-generated to <DataDir>/jwt_secret on first start
    # login_enabled: false           # when omitted: local password login is off by default when OIDC is enabled; explicitly true is an emergency switch
  # optional: Authentik / generic OIDC login. When PFM and Homekeeper use the same Authentik,
  # each app creates its own Provider/Application; accounts are unified by Authentik.
  oidc:
    enabled: false
    issuer: "https://auth.example.com/application/o/pfm/"
    client_id: "pfm"
    client_secret: "replace-with-oidc-client-secret"
    redirect_url: "https://pfm.example.com/auth/oidc/callback"
    allowed_groups: ["pfm-users"]
    admin_groups: []                 # members of these groups are marked as PFM admins after login
    default_provider_ids: []         # default storage providers for auto-created users; if empty, an admin must assign a root directory
```

Storage provider configuration is not in this file: when adding a provider, fill in the form according to the driver metadata; it is stored in the database.

Authentication notes: after OIDC is enabled, the `users` table is still kept (for file ownership, quotas, admin flags, etc.); on the first OIDC login, the local user is associated by `(issuer, subject)`: by default, an existing local user is matched automatically by username, otherwise an account is created automatically; this can be disabled with `auto_create_users` / `link_existing_by_username`.
`allowed_groups` / `admin_groups` rely on group claims in the ID token; the corresponding scope/attribute mapping must be configured in the Authentik Provider. Clients use the JWT issued by PFM itself, not the Authentik access token directly.

## API conventions

- **Form**: pure REST/JSON (`net/http`). Business APIs uniformly use `POST /api/<domain>/<action>` (e.g. `POST /api/file/list`) with a proto3 JSON request body; a few plain HTTP endpoints (`/health`, login, file streams, public shares, `/dav`, static resources) use GET.
- **Routing**: business routes are centralized in `server/route_table.go`; adding an endpoint = adding a handler under `api/` + registering one line here; plain HTTP endpoints are in `server/router.go`.
- **Responses**: uniform `BaseResp` (`code` / `message` / `data`); the login endpoint is the exception, using HTTP 401 to signal credential errors.
- **Authentication**: after login (Authentik / OIDC or local account), PFM issues an HS256 JWT, and requests carry `Authorization: Bearer <token>`; `/api/admin/*` requires an admin; `/dav` uses a WebDAV account separate from login accounts (HTTP Basic, must be accessed over HTTPS); previews and downloads initiated by the browser / WebView use the single-file ticket issued by `POST /api/file/preview-ticket` instead — do not put the access token in a URL.

## License

This project is released under the **GNU AGPL-3.0** (see `LICENSE`).

---

Last updated: 2026-12-30
