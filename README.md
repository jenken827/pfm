[English](README.en.md) | 简体中文

# PFM

**PFM（Personal File Manager）的服务端**：单个自包含的 Go 二进制，纯 REST/JSON，负责虚拟目录、
存储调度、账号与权限。前端在独立仓库 [pfm-frontend](https://github.com/jenken827/pfm-frontend)
（Flutter 客户端「云坞」，Android / iOS / HarmonyOS NEXT（OHOS）/ Windows / macOS / Linux）。

浏览器端不用装客户端：服务端内置一套 Web UI（原生 HTML/CSS/JS，`//go:embed` 进二进制，
无构建步骤），与后端同一次发布。

## 定位：个人文件管理应用

PFM 不是简单的网盘聚合软件，而是一个**个人文件管理应用**：目录、标签、历史版本、回收站、权限与分享都由 PFM 自己维护，网盘只是存放字节的存储介质之一。PFM 不接入网盘的生态，也不通过网盘客户端操作文件，因此在网盘客户端里做的移动、重命名、分享等动作不会反映到 PFM 的目录树中。

但这并不意味着 PFM 与网盘客户端只能二选一，二者可以并存：网盘客户端可以继续用来访问和分享公共资源，PFM 则专注于管理个人的私有文件。

## 概念：存储提供者

「存储提供者」是实际存放文件字节的地方：本地磁盘、S3 / 对象存储、网盘——任何能存字节的东西。
PFM 的目录树与文件元数据由自己维护，提供者只负责放字节，下面所有特性都建立在这个分离之上。

## 特性

**虚拟目录与文件**

- 目录树、文件名、标签、历史版本、回收站由服务端元数据维护，与提供者内部的目录结构无关
- 列表 / 移动 / 复制 / 重命名 / 回收站只改元数据，不请求提供者官方接口，天然避开其限频
- 一条内容可有多份副本，分布在多个提供者上；加副本、换提供者都不动目录与元数据
- 内容按 BLAKE3 去重，命中即秒传；分片上传 + 断点续传
- 文件夹级加密（支持加密的云盘驱动；`local` 驱动始终明文）
- 直链下载：客户端直取提供者签发的链接；不满足条件时自动回退服务端代理
- 缩略图、图片 / 视频 / 文本 / 文档预览；文件名与标签检索；历史版本上限可配
- 分享链接：有效期、访问次数上限、签名校验，可随时取消
- 用户之间按归属隔离；管理员特权只作用于管理功能，不能操作他人文件

**存储提供者**

- 驱动插件化：进程外运行、与宿主同权限，核心只内置 `local` 驱动，网盘驱动按插件分发
- 三类插件：存储驱动 `driver`、离线下载后端 `downloader`、MCP 工具 `tool`；装卸 / 回滚不用重启服务
- 管理员给用户分配可用提供者作为上限；用户在创建目录时从中选择，子目录继承父目录、最终取交集
- 上传按目录绑定自动分发到目标提供者，一次上传、多副本各取所需
- 读取源可按目录设置优先级（未设置时沿祖先链继承，最终按全局顺序），读取失败自动切换下一个候选

**访问方式**

- Flutter 客户端（独立仓库 `pfm-frontend`）：Android / iOS / HarmonyOS NEXT（OHOS）/ Windows / macOS / Linux
- 内置 Web UI：浏览器里管理文件、用户、存储源、分享、离线下载、MCP 令牌、WebDAV 账号
- WebDAV：挂载成网络盘，读写走同一套虚拟目录
- MCP 服务端：AI 客户端可列目录、读文件、取下载链接，按需开启写入
- 应用接入：其他自研应用通过 Authentik 账号授权接入，用 App 凭据 + `/api/app` + Go SDK 存附件，与相册备份共用同一份物理副本

**运维**

- 单二进制 + 配置文件 + 数据目录；怎么常驻（systemd / 容器 / 进程管理器）由部署方决定
- SQLite（纯 Go，默认）/ PostgreSQL / MySQL
- 用户空间配额、目录隔离
- 离线下载：HTTP / 磁力 / 种子，任务状态每 5 秒对账一次
- 服务端目录备份：定时（cron）+ Watch 增量，把宿主机目录备份进虚拟目录
- 客户端备份：相册、通讯录、短信、通话记录、设备目录（HarmonyOS NEXT 首版仅支持图片相册备份）
- 应用接入：按凭据限频 + 审计日志（审计表可定时清理）
- 账号体系：Authentik / OIDC 或本地账号登录，由服务端签发 HS256 JWT；WebDAV 独立账号；MCP 与应用接入各有独立令牌

## 技术栈

- **后端**：Go 1.26+，`net/http` + REST/JSON（proto 只定义数据结构，走 proto3 JSON）；GORM +
  SQLite / PostgreSQL / MySQL；驱动以元数据描述自身配置，前端表单据此自动渲染。
- **客户端**：独立仓库 `pfm-frontend`，Flutter + `flutter_bloc` / `go_router` / `Dio`，
  与后端共用 `pfm-proto` 的 Dart 包。
- **契约**：`pfm-proto`（数据结构 + GORM 实体 + Dart 包）与 `pfm-plugin-sdk`（插件 ABI）是独立仓库，
  按 tag 依赖；宿主不生成任何代码，`go build` 只需要 Go 本身。

## 核心设计要点

- **元数据与字节分离**：目录、文件名、标签、历史版本都在服务端元数据里，提供者只存字节；
  于是列表 / 移动 / 重命名是纯数据库操作，既快又不消耗提供者配额。
- **落盘目标可推导**：目录绑定 ⊆ 管理员分配集，子目录继承父目录后再取交集；一次上传按绑定分发，
  缺少的副本可以后补，不必重复上传。
- **归属与权限**：文件按所有者隔离；管理员只多做管理功能，不能读写他人文件。

## 架构

```mermaid
flowchart TB
    Client["客户端<br/>Flutter App / Web UI"]

    subgraph Core["PFM 服务端"]
        direction TB
        API["业务接口层"]
        Meta[("元数据<br/>虚拟目录树")]
        Engine["存储调度<br/>驱动抽象层"]
        API <--> Meta
        API --> Engine
    end

    subgraph Providers["存储提供者（任意挂载）"]
        direction LR
        Local["本地磁盘"]
        S3["S3 / 对象存储"]
        Cloud["网盘<br/>内置驱动或插件"]
    end

    Client <-->|"REST + 流式传输"| API
    Engine <-->|"只搬字节"| Local
    Engine <--> S3
    Engine <--> Cloud
```

- 客户端只跟服务端打交道，看到的目录树来自本地元数据，与存储提供者内部的目录结构无关。
- 存储提供者只是「放字节的地方」，挂本地盘、S3 桶还是网盘，对上层是同一套接口。
- 移动 / 重命名 / 复制 / 列表只改元数据；只有上传与读取字节时才经过驱动。
- 因此换提供者、加副本、一份内容多副本共存，都不影响虚拟目录与元数据。

## 仓库结构

```text
.
├── api/                # REST 业务处理器
├── server/             # HTTP 服务、路由表、中间件、WebDAV、内置 Web UI
├── internal/
│   ├── service/        # 业务编排
│   ├── db/             # 数据访问层
│   ├── storage/        # 上传调度、提供者解析、副本维护
│   └── ...             # auth / config / download / thumbnail / backup / mcp
├── driver/             # 内置存储驱动（只有 local）；orm/ 为宿主侧实体转换
├── cmd/                # cobra 子命令：server / user / plugin / cleanup-* 等
├── pkg/                # 通用库
├── config.example.yaml # 配置示例
└── dev.sh              # 构建 / 运行 / 测试统一入口（代码生成在契约仓库）
```

## 如何开发

### 开发环境

| 组件 | 要求 | 用途 |
|------|------|------|
| Go | 1.26+ | 后端编译与测试 |
| pfm-plugin-sdk | 见下方说明 | 插件 ABI 与驱动值类型，宿主与插件共用的唯一契约 |
| pfm-proto | 见下方说明 | 应用侧 protobuf：Go 数据结构 + GORM 实体 + Dart 包（都已入库，build 即可用） |
| Node.js | 能跑 `node --test` 即可 | Web UI 测试（可选） |
| golangci-lint | 任意较新版本 | 代码检查（可选） |
| Flutter / Dart | Flutter 3.47+（Dart `^3.13.0`） | 只有客户端仓库 `pfm-frontend` 需要 |
| Flutter OHOS + HarmonyOS SDK/CLT | 可选 | 仅在构建 HarmonyOS NEXT 客户端（HAP，5.x / API 17+）时需要 |
| Rust + Android NDK / OHOS Rust target | 可选 | 客户端 BLAKE3 原生加速（Android / HarmonyOS NEXT，在 `pfm-frontend` 里构建） |
| PostgreSQL / MySQL | 可选 | 默认 SQLite 是纯 Go 实现，无需额外安装 |

宿主**不生成任何代码**：`.proto`、Go 结构、GORM 实体、Dart 包都在 `pfm-proto` 仓库生成并入库。
所以 `go build` 只需要 Go 本身——不需要 buf / protoc 系列工具；要改 proto 才需要那些，
而且是在 `pfm-proto` 里用它的 `./dev.sh proto`。

### 上手

契约与客户端都在独立仓库里，宿主按 tag 依赖它们（`go.mod` 的 `require`，`go build` 自动取，
**不需要**先把仓库 clone 到旁边）：

| 仓库 | 内容 |
|---|---|
| [`pfm-plugin-sdk`](https://github.com/jenken827/pfm-plugin-sdk) | 插件 ABI、驱动值类型、插件运行时 |
| [`pfm-proto`](https://github.com/jenken827/pfm-proto) | 应用侧 protobuf（Go 数据结构 + GORM 实体 + Dart 包 `pfm_proto`） |
| [`pfm-frontend`](https://github.com/jenken827/pfm-frontend) | Flutter 客户端（只有做客户端时才需要） |

要同时改这两个契约仓库时，用工作区把目录并起来（`go.work` 不入库）：

```bash
go work init . ../pfm-plugin-sdk ../pfm-proto
```

```bash
git clone <repo> && cd pfm
cp config.example.yaml data/config.yaml # 按需改 db / server_url / sign_token
bash dev.sh build                       # 编译为 ./pfm
./pfm -d ./data user add <用户名>        # 本地认证没有注册入口，用户需手动创建；启用 OIDC 后可自动建号
./pfm server -d ./data                  # 启动服务；health 检查 /health
```

不想自己编译的话，[Releases](https://github.com/jenken827/pfm/releases) 里有现成的二进制：

| 平台 | 文件 |
|---|---|
| Linux x86_64 | `pfm_<版本>_<日期>-<commit>_linux-amd64.tar.gz` |
| Windows x64 | `pfm_<版本>_<日期>-<commit>_windows-amd64.zip` |

解压出来是同名的 `pfm`（Windows 上是 `pfm.exe`）、`config.example.yaml` 和 `LICENSE`，
`./pfm version` 查版本；`checksums.txt` 是各包的 SHA-256。要自己打包就用
`bash scripts/package.sh --version <版本> --goos linux|windows`。

客户端在独立仓库 [`pfm-frontend`](https://github.com/jenken827/pfm-frontend)（Flutter），用它的 `dev.sh`：

```bash
cd ../pfm-frontend
bash dev.sh get                     # 拉依赖（puro flutter pub get）
bash dev.sh build_runner            # 路由 / 序列化代码生成
bash dev.sh run windows             # 运行（设备名可省略，如 android / chrome）
bash dev.sh build android           # 构建 APK，产物另存 release/
bash dev.sh build ohos              # 构建 HarmonyOS NEXT HAP（需 OHOS 版 Flutter 与 HarmonyOS SDK）
```

登录页填服务端地址，用上面创建的本地账号，或通过 Authentik 账号登录。HarmonyOS NEXT 的构建与签名、
各平台差异见 `pfm-frontend` 的 README。后端这边常用任务（`build` / `run` / `test` /
`test-web` / `lint` / `clean` / `proto` 等）都由 `bash dev.sh` 分发，`bash dev.sh help` 可看全部。

构建产物是单个自包含的 Go 二进制，怎么常驻（systemd、容器、进程管理器…）由部署方决定；配置文件默认读 `<DataDir>/config.yaml`，也可用 `-c` 指定。改了 `server/webui/` 需要重新 `bash dev.sh build` 才会生效。

### 提交前检查

`scripts/check.sh` 与 CI（`ci.yml`）跑同一套检查：gofmt、`go vet`、`go build`、`go test`、Web UI 测试。

```bash
bash scripts/check.sh                # 全量
bash scripts/check.sh --fast         # 只做格式 / vet / 编译

git config core.hooksPath .githooks  # 可选：装成 pre-push 钩子，推送前自动跑
```

装了钩子后，临时跳过用 `SKIP_CHECK=1 git push`。

## 如何开发驱动

驱动只负责「字节怎么进、怎么出」，目录树、移动、重命名、回收站、秒传判定、副本调度、权限与加密编排全在核心完成。所以对接一个网盘通常只用到它官方 API 的少数几类接口：上传、下载（或取直链），需要按目录寻址时再加一个列目录。

1. **声明元数据**：填 `native.DriverInfo`（身份 `driver_id`、显示名、图标、配置表单字段、能力列表）。前端「新增存储源」的表单据此自动渲染，不需要改前端。
2. **实现必选接口** `types.StorageDriver`：`GetType` / `GetName` / `GetConfig` / `GetProviderConfig`，加上两个内容面能力——
   - `Upload`：把明文源文件写到提供者，返回 `[]FileRef`（大文件由驱动自己决定怎么分片）；
   - `Open`：按 `FileRef` 打开字节流，支持按 offset 裁剪以便断点续传与 Range 播放。
   落到提供者的哪个物理目录也由驱动决定：`types.AllocateUploadDir` 配合 `DirBackend` 提供「年 / 月 / 数字子目录」分片，按 ID 寻址的提供者直接用自己的 ID 即可。
3. **按需实现可选能力**（实现即生效，不实现也不影响基本可用）：

   | 能力 | 接口 | 作用 |
   |------|------|------|
   | 直链 | `types.DirectLinker` | 客户端直连提供者取字节，省服务端带宽；不满足条件时核心自动回退代理下载 |
   | 远端枚举 | `types.RemoteLister` | `cleanup-storage-orphans` 逆向清理存储侧孤儿文件 |
   | 批量删除 | `types.BatchDeleter` | 删除 / 清空回收站时批量清理远端对象 |
   | 配置回写 | `types.ConfigPersisterSetter` | token 续期后写回提供者配置 |

4. **注册**：在 `init()` 里 `types.RegisterStorageDriverWithMetadata(ctor, metadata)`，内置驱动在 `driver/driver.go` 里 import 一行即生效。
5. **要独立分发就打成驱动插件**：加一个 `plugin.json`（`kind: "driver"` + `driver_id` + `exec` + `abi_version`），`main` 里 `func main() { sdk.MustServe("<driver_id>") }`；宿主打开 `plugin.enabled` 后通过 loopback RPC 调用同一个驱动。插件与宿主同权限运行，只应安装可信来源的二进制。装 / 删 / 回滚插件不用重启服务：`pfm plugin install` 会向运行中的实例发 `SIGHUP` 重新扫描插件目录并重建受影响的 provider（手工等价 `pfm plugin reload` 或 `kill -HUP <pid>`）。

边界：驱动包只能依赖插件 SDK（`github.com/jenken827/pfm-plugin-sdk` 的 `driver/types`、
`driver/cryptostream`、`pkg/crypt`、`plugin/sdk`、`proto/gen/abi`、`proto/gen/plugin`）和公共库，
**不要 import 宿主模块的任何包**（`internal/*`、宿主的日志与配置包），也**不要** import
`github.com/jenken827/pfm-proto`——那是后端与前端的应用侧契约，插件只要 SDK 的 ABI 类型。插件是独立进程、独立发布物，一旦依赖宿主内部实现，两个仓库就重新绑死了。

## 其他类型的插件

`plugin.json` 里的 `kind` 决定宿主怎么用它，目前有三种：

| kind | 身份字段 | 作用 |
|------|----------|------|
| `driver` | `driver_id` | 存储驱动，覆盖同 id 的内置驱动 |
| `downloader` | `downloader_id` | 离线下载后端（提交任务 / 查进度 / 取消） |
| `tool` | `tool_id` | 给 MCP 客户端扩展工具（工具名 `<tool_id>.<name>`） |

`downloader` 类型的插件负责对接真正的下载器（aria2、qBittorrent …），示例实现见
`pfm-plugin-downloader-aria2`。`tool` 类型的插件只提供工具与执行逻辑，MCP 的协议层、
鉴权、scope、审计都在核心（见「MCP 服务」一节）。下载产物落在**宿主机**上，算 BLAKE3、建文件记录、
分发到各存储提供者这些入库动作仍由核心完成；插件不碰数据库。

```yaml
plugin:
  enabled: true
  dir: plugins

downloader:
  plugin: aria2        # 用哪个 downloader_id；留空则离线下载不可用
  options:             # 原样下发给插件（由插件解释）
    endpoint: http://127.0.0.1:6800/jsonrpc
    token: ""
    timeout: "30"
```

宿主不订阅下载器的推送：每 5 秒对齐一次任务状态（`internal/download/reconcile.go`），
所以下载器重启、暂停、改选文件这些变化最多 5 秒后收敛。

## MCP 服务（AI 客户端接入）

pfm 可以作为 MCP（Model Context Protocol）服务端，把虚拟文件树交给 AI 客户端使用：列目录、搜索、读文本 / 图片、取下载链接，按需开启建目录 / 写入 / 移动 / 改名 / 进回收站 / 分享。

- **形态**：`POST /mcp`（与主服务同端口），Streamable HTTP + JSON-RPC；同时支持无状态的最新版协议与带 `initialize` 握手的旧版，客户端按自身能力协商。
- **默认关闭**：`mcp.enabled` 未打开时连路由都不注册。
- **凭据**：`mcp_tokens` 表里的令牌，可限定读 / 写与可见根目录、可设过期、可随时撤销；库里只存 sha256，明文只在创建时打印一次。令牌**只对 `/mcp` 生效**，不能拿去调 REST；登录 JWT 也能用（本机调试）。

```bash
bash dev.sh build
./pfm -d data mcp token create --user alice --name laptop [--read=false] [--write] [--root <文件夹ID>] [--days 90]
./pfm -d data mcp token list
./pfm -d data mcp token revoke <id>
./pfm -d data mcp tools          # 当前注册了哪些工具（含来源）
```

客户端侧（支持 HTTP 的直接填 URL；只认 stdio 的客户端用 `npx mcp-remote` 转发）：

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

只认 stdio 的客户端（多数桌面客户端）用内置桥转发，不必再装 npx 转发器：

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

`pfm mcp stdio` 从 stdin 读 JSON-RPC、转发到 `/mcp`、把响应写回 stdout（诊断走 stderr）。
默认连**本机监听地址**（对外地址常是域名 / 反代 / 没改的示例值，猜错就静默连到别处），
要连远端用 `--url`。

Web UI 也有「MCP 令牌」页（`#/mcp`）：签发 / 查看 / 撤销，创建后直接给出可粘贴的客户端配置。

只读工具：`list_files` / `stat_file` / `search_files` / `recent_files` / `trash_list` / `read_text` / `read_image` / `download_link` / `share_links_list` / `providers_list`。

写工具（`mcp.allow_write` 与令牌 `--write` **都**打开才会出现在工具列表里）：`create_folder` / `write_text_file` / `rename_file` / `move_file` / `delete_file` / `restore_file` / `update_tags` / `create_share_link` / `cancel_share_link` / `create_offline_download` / `sync_file_providers`。

边界与约束：

- 所有工具只经 `internal/service`，与 REST 走同一条链路——归属隔离、秒传、落盘分发、回收站语义完全一致。
- 删除只进回收站；`empty_trash` / `delete_permanently` 这类不可逆操作不暴露。
- `read_text` 有字节上限（`mcp.max_read_bytes`，默认 256KB），图片走缩略图档位，大文件只给 12 小时有效的单文件下载链接。
- 令牌限定根目录时，令牌视角的 `/` 就是那个目录，路径解析天然出不去；`..` 一律拒绝。
- 每次调用记一行审计日志（工具 / 用户 / 令牌 id / 耗时 / 路径类参数），正文与凭据不记。
- 工具可扩展：`kind=tool` 插件提供额外工具，在 MCP 里叫 `<tool_id>.<name>`；协议版本协商、鉴权、scope、审计仍由核心统一处理，插件需要文件字节时走宿主回调（凭据是本次调用临时签发的，5 分钟失效）。

## 应用接入（其他自研应用的文件后端）

除了人和 AI 客户端，PFM 还可以给**自研业务应用**当文件后端：应用把附件字节交给 PFM，
自己只留 `file_id` 与元数据，于是「记账小票」与「相册备份」里的同一张图只占一份物理空间
（内容按 BLAKE3 去重，删除时按 hash 引用计数跳过仍被别的记录引用的副本）。

凭据是**账户级之外**的第三类长期凭据（与 WebDAV 账号、MCP 令牌并列），刻意做小：

- 自助授权：应用服务端先向 PFM 登记 `request_id`/`poll_secret`，用户在浏览器打开
  `/connect/homekeeper?request_id=...`，通过 Authentik / OIDC 登录（未启用 OIDC 时回退本地账号）
  并确认前缀目录后，PFM 以当前用户身份创建凭据；应用服务端凭 `poll_secret` 轮询，明文只在
  10 分钟内可领取。Homekeeper 的「设置 → PFM 存储」走的就是这条路，普通用户不需要管理员代签；
- 也可以在云坞客户端「设置 → 应用凭据」查看/撤销自己名下的凭据；
- 命令行方式：`pfm app-credential create --user <用户名> --client homekeeper --root <目录ID> --scopes read,write,delete,ticket`；
- `pfm app-credential list [--user <用户名>]` 列出凭据，并显示每条凭据的**根目录**（相对用户根，
  如 `/homekeeper`）；`create` 的 stderr 摘要里也会打印 root 的 file_id；
- 令牌明文形如 `pfm_app_…`，库里只存 sha256，明文只打印一次；撤销 = 删行，立即失效；
- 凭据绑定**一棵子树**：应用视角的 `/` 就是 `--root` 那个目录，越界一律按"不存在"拒绝；
- scope 只有四个：`read` / `write` / `delete` / `ticket`，默认全空；没有分享、没有管理员、
  没有离线下载；
- 应用接口挂在 `/api/app/**`，是独立的路由白名单，`/api/admin/**`、令牌管理、WebDAV 账号
  这些路径在那一侧**不注册**；
- 每次调用异步写一行审计（`app_access_logs`：凭据 / 路径 / 状态码 / 字节 / 耗时 / 来源 IP），
  按凭据限频（默认突发 600、约 50 rps），超频返回 `RATE_LIMIT_EXCEEDED`；
- 审计表不自动清理：`pfm app-audit prune --days 90 [--dry-run]` 交给定时任务。

接入用同仓库的 Go SDK（`github.com/jenken827/pfm-proto/client`）：

```go
c, _ := client.New(client.Config{BaseURL: pfmURL, Token: pfmToken})
dir, _ := c.EnsureDir(ctx, "homekeeper/2026/10")
up, _ := c.UploadBytes(ctx, dir, "a.jpg", data)   // 命中秒传时零字节
body, meta, _ := c.Content(ctx, up.GetFileId(), client.ContentOptions{Thumb: "large"})
```

默认是**代理**模式：应用前端拿到的始终是应用自己域名下的稳定 URL，由它服务端带凭据去 PFM
取字节再转发——PFM 不必暴露到公网，应用凭据也永远不进浏览器。需要直连时用
`c.Ticket(...)` 换单文件短期票据。

## 配置示例

完整字段见仓库根的 `config.example.yaml`，这里只列必须自己决定的几项：

```yaml
schema:
  port: 10999

server_url: http://127.0.0.1:10999   # 对外地址，用于生成公开分享链接
sign_token: 换成一个稳定随机串        # 更换后旧分享链接失效

db:
  type: sqlite3                      # 也可用 PostgreSQL / MySQL
  name: data.db

auth:
  local:
    jwt_secret: ""                   # 留空则首次启动自动生成到 <DataDir>/jwt_secret
    # login_enabled: false           # 不填时：启用 OIDC 默认关闭本地密码登录；显式 true 为应急开关
  # 可选：Authentik / 通用 OIDC 登录。PFM 与 Homekeeper 使用同一个 Authentik 时，
  # 两个应用各自建 Provider/Application，账号由 Authentik 统一。
  oidc:
    enabled: false
    issuer: "https://auth.example.com/application/o/pfm/"
    client_id: "pfm"
    client_secret: "replace-with-oidc-client-secret"
    redirect_url: "https://pfm.example.com/auth/oidc/callback"
    allowed_groups: ["pfm-users"]
    admin_groups: []                 # 这些组的成员登录后标记为 PFM 管理员
    default_provider_ids: []         # 自动新建用户时默认分配的存储提供者；留空需管理员分配根目录
```

存储提供者的配置不在这个文件里：新增提供者时按驱动元数据填表，存进数据库。

认证说明：启用 OIDC 后，`users` 表仍保留（用于文件归属、配额、管理员标记等），首次 OIDC
登录按 `(issuer, subject)` 关联本地用户：默认按用户名自动关联已有本地用户、否则自动建号，
可用 `auto_create_users` / `link_existing_by_username` 关闭。
`allowed_groups` / `admin_groups` 依赖 ID token 中的组声明，需在 Authentik 的 Provider 中
配置对应 scope/属性映射。客户端使用 PFM 自己签发的 JWT，不直接使用 Authentik access token。

## 接口约定

- **形态**：纯 REST/JSON（`net/http`）。业务接口统一 `POST /api/<域>/<动作>`（如 `POST /api/file/list`），请求体为 proto3 JSON；少数裸 HTTP 接口（`/health`、登录、文件流、公开分享、`/dav`、静态资源）用 GET。
- **路由**：业务路由集中在 `server/route_table.go`，新增接口 = 在 `api/` 加处理器 + 这里注册一行；裸 HTTP 接口在 `server/router.go`。
- **返回**：统一 `BaseResp`（`code` / `message` / `data`）；登录接口例外，用 HTTP 401 表达凭据错误。
- **鉴权**：登录（Authentik / OIDC 或本地账号）后由 PFM 签发 HS256 JWT，请求带 `Authorization: Bearer <token>`；`/api/admin/*` 要求管理员；`/dav` 使用与登录账号解耦的 WebDAV 独立账号（HTTP Basic，须经 HTTPS 访问）；浏览器 / WebView 发起的预览与下载改用 `POST /api/file/preview-ticket` 签发的单文件票据，不要把 access token 拼进 URL。

## 许可证

本项目以 **GNU AGPL-3.0**（见 `LICENSE`）发布。

---

最后更新：2026-12-30
