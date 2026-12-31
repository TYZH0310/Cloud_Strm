# Cloud STRM

Cloud STRM 是一个自托管的**夸克TV → 本地 STRM 自动生成与播放工具**：直接连接夸克TV接口，把云盘目录增量映射为 `.strm` 播放指针，并把字幕、NFO、图片等旁挂文件下载到本地。内置的 302 播放路由可以把生成的 `.strm` 地址解析到同一任务的清单并换取夸克临时播放地址，因此无需额外部署 OpenList；也可以把站点 URL 指向已有的 OpenList / 反向代理网关。

- **直连夸克TV**：内置扫码登录、令牌自动续期与失效提示，一个服务只保存一个夸克账号。
- **自动 STRM**：视频生成同名 `.strm`，内容为「站点 URL + 可配置 URL 前缀 + 完整挂载路径 + 源文件相对路径」，中文、空格及 URL 特殊字符会逐段编码。
- **内置 302 播放**：播放器访问生成的 `.strm` URL 时，服务按任务清单找到源视频 FID，调用夸克 `streaming` 接口并以 `302 Found` 跳转到浏览器可播放的转码地址（无转码地址时回退原始下载地址）；无需在客户端保存夸克令牌。首次成功同步前没有清单，URL 返回 404。
- **旁挂文件**：按扩展名下载字幕、NFO、元数据与图片，保留源目录结构。
- **增量与安全清理**：重复运行只写变化项；只清理本任务清单内、本次完整扫描确认已消失的文件。遇到网络、权限或下载错误时不会清理；未纳入清单的用户文件不会被覆盖或删除。
- **定时与手动运行**：支持 5 段 cron 与 `@every` 间隔，支持立即运行、取消、查看历史与日志。
- **中文管理界面**：内嵌在一个 Go 二进制中，无 Node 运行时、无外部 CDN；可管理任务、账号与运行记录。
- **独立架构镜像**：x86-64、ARMv7-32、ARMv8-64 各自构建并推送独立标签。

## 工作方式

```text
夸克 App ──扫码授权──▶ Cloud STRM（本服务）
                         │  OAuth + 签名 API
                         ▼
                   夸克TV 云盘接口
                         │
            ┌────────────┴────────────┐
            ▼                         ▼
  生成 {output}/…/影片.strm       下载 {output}/…/影片.srt、.nfo、封面图
  内容: {站点URL}{前缀}{挂载}/{相对路径}
            │
            ▼
  播放器/浏览器 ──.strm URL──▶ Cloud STRM /d/夸克TV/… ──302──▶ 夸克临时播放地址
  （也可把站点 URL 指向外部 OpenList / 反向代理网关）
```

内置播放不经过管理台登录校验，也不下载或转存视频数据：服务只按清单查询源 FID、向夸克换取临时播放地址并返回 302，媒体数据由播放器从夸克 CDN 拉取；在浏览器地址栏直接打开 `.strm` 中的 URL 即可进入夸克转码播放地址。请把「站点 URL」设置为播放器可访问的本服务地址，并保持 URL 前缀、挂载路径与任务一致。若你的客户端无法直连夸克 CDN、需要额外请求头或希望由外部网关统一鉴权，可把站点 URL 指向 OpenList / 反向代理网关，`.strm` 格式不需要改变。

## 快速开始（Docker Compose）

要求：Docker Engine 24+ / Docker Desktop，以及 Compose v2。三种架构的镜像由仓库的 GitHub Actions 构建，见下方「镜像与发布」。

```bash
# Linux 上先建目录并交给容器内的 UID/GID 1000（Windows / Docker Desktop 可忽略 chown）
mkdir -p data strm
sudo chown -R 1000:1000 data strm

# 使用当前目录的 Dockerfile 构建本机架构并启动
docker compose up -d --build
docker compose logs -f cloudstrm
```

浏览器打开 `http://<服务器IP>:8080`：

1. 首次进入按提示设置管理员密码（至少 8 个字符）。
2. 进入「夸克账号」→「生成登录二维码」，用手机夸克 App 扫码并确认授权。
3. 进入「任务」→「新建任务」：可点击「浏览」选择夸克云盘目录作为任务根目录（默认 `0` 为根目录），填写站点 URL、URL 前缀、挂载路径、本地输出目录与执行计划。
4. 保存后可点「立即生成」验证结果，或等待定时触发。`data/` 是程序数据目录，`strm/` 是 `docker-compose.yml` 中的示例输出目录。

`docker-compose.yml` 默认使用 `TZ=Asia/Shanghai`；可按需要修改为其他 IANA 时区。容器内程序以 UID/GID 1000 运行，`./data` 与 `./strm` 必须对该 UID 可写；NAS 权限特殊时可临时在 Compose 中设置 `user: "0:0"`。

如果你已经把镜像推到了自己的仓库，可把 `docker-compose.yml` 中的 `build:` 换成：

```yaml
image: ghcr.io/<owner>/<repo>:latest-amd64   # 按宿主机架构选择 amd64 / armv7 / arm64
```

## 离线镜像包（.tar.gz）

当前交付目录的 `dist/` 已生成三个可直接用 `docker load` 导入的 Docker 镜像归档（外层为 gzip 压缩的 Docker archive；`dist/` 被 Git 忽略，不随源码提交）：

| 文件 | 目标平台 | 导入后的镜像标签 |
|---|---|---|
| `dist/cloudstrm-1.1.0-amd64.tar.gz` | x86-64（`linux/amd64`） | `cloudstrm:1.1.0-amd64` |
| `dist/cloudstrm-1.1.0-armv7.tar.gz` | ARMv7 32 位（`linux/arm/v7`，GOARM=7） | `cloudstrm:1.1.0-armv7` |
| `dist/cloudstrm-1.1.0-arm64.tar.gz` | ARMv8 64 位（`linux/arm64`） | `cloudstrm:1.1.0-arm64` |

这些包内是 Linux 容器镜像（不适用于 Windows containers 模式）；请按 Docker 宿主机的 CPU 架构导入。Windows 宿主机需要启用 WSL2 或 Hyper-V 并以 Linux containers 模式运行 Docker Desktop 等 Linux 容器引擎。

```bash
# 在普通 x86-64 Linux / NAS / Windows(Linux containers) 上使用 amd64 包
docker load -i dist/cloudstrm-1.1.0-amd64.tar.gz
docker image inspect cloudstrm:1.1.0-amd64 --format '{{.Architecture}} {{.Config.User}} {{.Config.Entrypoint}}'

# 使用离线镜像启动（不需要构建）；默认使用 amd64 标签
docker compose -f docker-compose.offline.yml up -d

# ARMv7 / ARM64 分别设置标签后再启动：
CLOUDSTRM_IMAGE=cloudstrm:1.1.0-armv7 docker compose -f docker-compose.offline.yml up -d
CLOUDSTRM_IMAGE=cloudstrm:1.1.0-arm64 docker compose -f docker-compose.offline.yml up -d
```

PowerShell 中设置标签的写法为 `$env:CLOUDSTRM_IMAGE = "cloudstrm:1.1.0-armv7"`，然后再运行 `docker compose -f docker-compose.offline.yml up -d`。Linux 宿主机同样先按快速开始中的说明把 `./data` 与 `./strm` 交给 UID/GID 1000（或临时 `user: "0:0"`）。

归档完整性清单位于 `dist/SHA256SUMS.txt`，镜像与层的元数据位于 `dist/images-manifest.json`。Linux 上可执行 `cd dist && sha256sum -c SHA256SUMS.txt`；Windows 上可用 `Get-FileHash .\dist\cloudstrm-1.1.0-amd64.tar.gz -Algorithm SHA256` 对照。

**构建方式说明**：本机没有可用的 Docker daemon，因此这三个 `.tar.gz` 不是由 `docker save` 从本地 Docker 引擎导出，而是用与 `Dockerfile` 相同的运行时组成直接打包：官方 Alpine 3.21.10 minirootfs、官方 APK `ca-certificates-bundle` 与 `tzdata`、静态链接的 Cloud STRM 1.1.0 二进制、UID/GID 1000 运行账户及 `/config`、`/strm` 目录，再写成 Docker archive（含压缩层、配置、`manifest.json`）。已校验 gzip/tar 结构、配置与层 SHA-256、ELF 架构、入口/环境变量、证书与时区数据库；**尚未在本机实际执行 `docker load` 和容器启动验收**，首次在目标宿主机导入后请用上面的 `docker image inspect` 和访问管理台确认。在具备 Docker 和网络的环境下，仍可直接用 `docker compose up -d --build` 或让 GitHub Actions 构建官方推送镜像。

## 镜像与发布

仓库内含 [`.github/workflows/docker.yml`](.github/workflows/docker.yml)，对三个架构分别执行 `docker/build-push-action`，每个矩阵项只构建**单一平台**，生成各自独立的单架构镜像，而不是一个多架构 manifest 列表：

| 目标平台 | 矩阵标签 | 推送标签（main） | 推送标签（Git tag `v1.2.3`） | 附加别名（main / Tag） |
|---|---|---|---|---|
| x86-64 | `linux/amd64` | `latest-amd64` | `1.2.3-amd64` | `amd64` |
| ARMv7 32 位（GOARM=7） | `linux/arm/v7` | `latest-armv7` | `1.2.3-armv7` | `armv7` |
| ARMv8 64 位 | `linux/arm64` | `latest-arm64` | `1.2.3-arm64` | `arm64` |

- 推送到 `main` 会发布 `latest-<arch>` 与稳定别名 `<arch>`；推送 `v*` 标签会发布版本化标签；其他分支手动运行发布 `edge-<arch>`；Pull Request 只构建不登录也不推送。
- 默认镜像仓库是 `ghcr.io/<小写的 github owner>/<小写的 repo>`。使用自己的 GitHub 仓库时无需改 workflow；首次发布后到 GitHub Packages 设置可见性（或登录 GHCR：`docker login ghcr.io`）。
- 工作流用 `docker/setup-qemu-action` 在 x86 runner 上模拟 ARM 构建，`cache-from/cache-to: type=gha` 按架构隔离缓存。
- **本次交付的离线工作目录没有推到 GitHub，也未实际推送任何镜像**。在具备 Docker/GitHub 网络的仓库中启用 Actions 后即可按上述流程生成。

本机有 Docker Buildx 时，也可以手工分别构建三个单架构镜像：

```bash
docker buildx build --platform linux/amd64 --build-arg VERSION=1.1.0 -t cloudstrm:1.1.0-amd64 --load .
docker buildx build --platform linux/arm/v7 --build-arg VERSION=1.1.0 -t cloudstrm:1.1.0-armv7 --load .
docker buildx build --platform linux/arm64 --build-arg VERSION=1.1.0 -t cloudstrm:1.1.0-arm64 --load .
```

`Dockerfile` 是多阶段构建：`golang:1.24-alpine` 中做静态交叉编译（含 ARMv7 的 `GOARM=7`），产物复制到 `alpine:3.21`，安装 `ca-certificates` 和 `tzdata`，以非 root 用户运行。首次从零构建需要拉取基础镜像与 Go 依赖，GitHub runner 可访问外网；国内网络可配置 Go 代理与 Docker registry mirror。

## 任务配置

| 字段 | 说明 |
|---|---|
| 任务名称 | 仅用于展示 |
| 启用 | 控制是否参与定时调度；停用后仍可手动立即生成 |
| 站点 URL | 播放地址的对外地址，必须为 `http(s)://`，可以带基础路径。使用内置播放时填写播放器可访问的本服务地址（如 Cloudflare Tunnel 域名）；使用外部网关时填网关地址。不允许查询参数、锚点或账号密码 |
| URL 前缀 | 默认 `/d`；留空或填 `/` 表示无前缀；以 `/` 开头，不允许 `.`、`..`、`?`、`#`、反斜杠 |
| 挂载路径 | 播放 URL 的虚拟目录，例如 `/夸克TV` 或 `/媒体/夸克TV`；以 `/` 开头，不含 `..`。内置播放与外部网关都按此路径匹配 |
| 夸克根目录 FID | `0` 为整个云盘根目录；也可在界面点击「浏览」选一个夸克文件夹（任务只遍历该目录及子目录） |
| 本地输出目录 | 服务器/容器内的绝对路径，如 `/strm`；不能是磁盘根目录，不能与程序数据目录重叠，不同任务之间不能相同或嵌套（包括符号链接解析后的路径） |
| 执行计划 | 5 段 cron（分 时 日 月 周），如 `0 4 * * *`；或 `@every 6h`；最短间隔 1 分钟；按服务器时区解释（Docker 看 `TZ`） |
| 最小视频大小（MB） | 小于该值的视频不生成 STRM；`0` 不过滤。旁挂文件按扩展名独立处理，不受此大小过滤影响 |
| 视频扩展名 | 默认 `mp4, mkv, avi, mov, wmv, flv, ts, m2ts, rmvb, webm, mpg, mpeg, m4v, 3gp`；用逗号/分号/空格分隔，不区分大小写 |
| 旁挂文件扩展名 | 默认 `ass, srt, vtt, sub, ssa, sup, nfo, xml, json, jpg, jpeg, png, webp, gif, bmp`；原样下载，保留相对路径；留空表示不下载旁挂 |

### 生成规则

源云盘中的相对文件（相对任务根目录）`电影/示例 影片.mkv`，任务配置：

```text
站点 URL = https://media.example.com
URL 前缀 = /d
挂载路径 = /夸克TV
```

生成：

```text
{本地输出目录}/电影/示例 影片.strm
内容（单行 + 换行）：
https://media.example.com/d/%E5%A4%B8%E5%85%8BTV/%E7%94%B5%E5%BD%B1/%E7%A4%BA%E4%BE%8B%20%E5%BD%B1%E7%89%87.mkv
```

- 视频文件名的最后一个扩展名替换为小写 `.strm`；同名的不同容器（如 `Show.mkv` 与 `Show.mp4`）会竞争同一目标，本次运行会报错并保留旧文件，请调整过滤扩展名或源文件名。
- 字幕/元数据/图片保留原名、原扩展名、源目录结构。未命中的扩展名不下载。
- 最小大小过滤只影响视频；画面与旁挂文件的过滤是独立集合，同一扩展名不能同时出现在两个列表里，`strm` 是保留扩展名。
- 只创建包含输出文件的目录，不镜像空目录。源删除后仅移除本任务清单中记录且变空的相关目录，不动其它文件。

### 内置播放

- 播放器请求生成 URL 时，Cloud STRM 按「URL 前缀 + 挂载路径 + 源文件相对路径」匹配任务；`站点 URL` 的基础路径可以由反向代理保留或剥离。随后在任务的 `manifest.json` 中查找 `strm` 条目并取得 `source_fid`，优先调用夸克 `/file?method=streaming` 并从 `video_info` 取首个非空 HTTP(S) 地址，返回 `302 Found`、`Cache-Control: no-store`；没有可用转码地址时回退 `/file?method=download`。
- 播放 URL 不需要管理台登录，也不包含管理员或夸克令牌。该路径**没有内置签名或用户鉴权**：任何知道 URL 的人都能读取对应视频。请使用足够不可猜测的挂载路径，或在 Cloudflare Access / 反向代理层限制访问。
- 任务必须至少成功运行一次并已生成对应 STRM；删除任务后，其 URL 不再能解析（已生成的本地 `.strm` 文件不会被自动删除）。任务的站点 URL、前缀或挂载路径修改后，旧 `.strm` 文件中的前缀可能在下次成功同步前无法匹配。
- 播放跳转依赖夸克当前返回的播放/下载链接。浏览器能否解码最终视频取决于夸克转码结果及浏览器本身；若客户端无法直连夸克 CDN、需要额外请求头，或上游停止提供 TV 播放链接，可改用 OpenList / 反向代理作为外部播放网关。

### 增量、清理与不误删保证

- 每个任务在数据目录 `data/tasks/<任务ID>/manifest.json` 维护自己写入/接管（仅限内容与应生成 STRM 完全一致的已有文件）的文件清单。`runs.json` 保存最近 100 次运行与日志。
- **STRM**：逐字节比较所需内容；一致则不重写，URL/配置变更时重写。**旁挂**：来源 FID、大小、远端更新时间与清单一致且本地存在对应大小的文件时跳过，不重复下载。
- **不覆盖未管理文件**：目标路径上已存在但不在本任务清单里的文件不会被覆盖；STRM 仅在已有内容与应生成内容完全一致时接管。旁挂冲突会记录警告并跳过。
- **安全清理**只在以下条件全部满足时执行：根目录及所有子目录列举完整、没有任何列举/下载/写入/删除类错误、运行未被取消。否则本次只做无破坏的增量更新或直接跳过清理。由于下载失败而留下的旧旁挂不会被半截文件替换；新内容先写同目录临时文件、校验大小并 fsync，再原子重命名。
- 只删除清单记录的路径；若路径已变成目录/符号链接或删除失败，会保留清单并在之后重试。拒绝跟随/写入目标路径下的符号链接（根目录本身有意为挂载符号链接时可解析）。远程文件名中的路径分隔符、控制字符和 `..` 被拒绝。
- 清理后的空目录只限本次被清理文件所在的父目录，且只有实际为空才 `Remove`；不会触碰未管理文件。
- 取消运行或服务优雅关闭时会保存已完成的清单进度，不执行清理。删除任务配置只移除任务记录与运行簿记，**不会删除**已生成到输出目录的 STRM 与旁挂文件。

## 无 Docker 运行 / 本地开发

需要 Go 1.24+（开发验证使用 Go 1.27.5）。

```bash
go mod download
go build -trimpath -ldflags "-X cloudstrm/internal/app.Version=1.1.0" -o cloudstrm .
CLOUDSTRM_DATA_DIR=./data CLOUDSTRM_ADDR=:8080 TZ=Asia/Shanghai ./cloudstrm
```

Windows PowerShell：

```powershell
$env:CLOUDSTRM_DATA_DIR = "$PWD\data"
$env:CLOUDSTRM_ADDR = ":8080"
$env:TZ = "Asia/Shanghai"
go run .
```

环境变量：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `CLOUDSTRM_ADDR` | `:8080` | 管理界面与 API 的监听地址 |
| `CLOUDSTRM_DATA_DIR` | `./data` | 数据目录（`state.json`、任务清单与运行历史），要求持久化并限制访问权限 |
| `TZ` | 系统时区（镜像默认 `Asia/Shanghai`） | 定时计划解释与日志时间显示；浏览器显示本地时间 |

程序只写数据目录与任务配置的本地输出目录，不会写其它位置。

### 开发与测试

```bash
go vet ./...
go test ./...
go test -race ./...
```

当前测试覆盖：

- 夸克TV 签名、授权二维码 → 扫码确认 → 令牌响应、访问令牌失效时单次刷新并续期写回、目录分页、下载链接、业务失效标记、网络错误不泄露查询令牌的模拟协议测试。
- URL 构造/编码、路径安全、增量跳过、配置变更重写、旁挂变更下载、新增/删除清理、不覆盖未管理文件、只接管完全一致的 STRM、下载失败保留旧文件、目录部分失败不清理、根失败不动文件、同名冲突、路径穿越与 Windows 不支持的名称、符号链接拒绝（Linux CI 覆盖；Windows 无权限建符号链接时该子项跳过）。
- 任务校验与重叠、密码哈希/校验、状态持久化与快照隔离、每任务单并发、取消、服务停止、运行中断恢复、调度到点/忙跳过/停用重载。
- 真实 Store + Manager + Sync 引擎 + Quark 客户端（上游 HTTP mock）的集成测试：初始化管理员、登录会话/401、Cookie 会话、安全头、任务 CRUD、二维码登录、文件夹浏览、立即生成、运行日志、进行中拒绝编辑/删除、取消、配置更新后重跑、删除保留文件与登出；内置播放覆盖根目录/子目录、无管理会话、未知条目、非法路径、站点基础路径与任务删除后的回退。
- 三架构 Linux 交叉编译（`CGO_ENABLED=0`）在本地验证通过。**本地没有 Docker daemon 和真实夸克账号，镜像构建动作与真实扫码/客户端播放链路未在本机实测**；Dockerfile 与 Actions workflow 由语法/交叉编译和模拟协议覆盖，首次部署到真实环境时请先看运行日志确认上游接口仍兼容。

### 目录

```text
main.go                       启动、优雅关闭、环境变量
internal/store/               状态、密码 PBKDF2、任务校验（输出目录/URL/扩展名/cron）
internal/quark/               QuarkTV 客户端：签名、扫码登录、刷新、列表分页、下载
internal/syncer/              URL/文件名规划、清单、增量同步、清理、运行历史、调度器
internal/app/                 会话、登录限流、REST API、内置 302 播放路由、安全响应头、嵌入静态资源
web/static/                   零框架中文管理界面（index.html / style.css / app.js）
Dockerfile / docker-compose.yml
.github/workflows/            ci.yml 与三架构 docker.yml
```

## 安全说明

- 首次启动无默认密码，必须初始化管理员；密码使用 PBKDF2-HMAC-SHA256（310,000 次迭代、16 字节随机盐）保存，登录失败每 IP 每分钟最多 15 次。会话为 32 字节随机令牌，保存在内存中（服务重启后需重新登录），Cookie 为 `HttpOnly`、`SameSite=Lax`，HTTPS/反代 HTTPS 时带 `Secure`。
- 管理界面脚本/样式全部打包在二进制内，响应带 CSP、`nosniff`、拒绝 iframe 等头部。所有写接口要求 `application/json`，限制请求体 1 MiB。
- 夸克 token 与管理员哈希保存在 `data/state.json`，文件权限 0600、目录 0700；不会通过管理 API 返回。请保护宿主机/卷访问权限。
- 管理台没有内置 TLS。通过公网/远程访问时请放在 HTTPS 反向代理之后，并限制管理台的暴露范围。**内置播放 URL 与管理台使用同一监听端口，但无需管理登录，也不对播放 URL 签名或鉴权**；任何知道 `.strm` URL 的人都可以请求短期播放跳转。请使用不可猜测的挂载路径，并在 Cloudflare Access、反向代理或防火墙层控制访问。如果使用外部播放网关，则访问控制由该网关负责。
- 单选账号/管理员、单实例设计：不要在多个实例间共享同一数据目录或为同一输出目录并发运行多个进程；单个实例内每任务最多一个运行，重叠的输出目录配置会被拒绝。当前没有管理员重置密码 API，请备份数据目录。

## 已知限制

- 夸克TV 接口来自公开的 OpenList v4 夸克TV驱动行为，并补充登录网关 HTTPS 探测；它是未公开 API，夸克侧可能随时调整字段、错误码或风控。若接口变化，可能需要在 `internal/quark` 更新实现。
- 只支持一个管理员和一个夸克账号；内置播放只做清单解析和 302 跳转，不包含转码、媒体代理、防盗链签名、限速或 OpenList 配置生成。若同时配置多个任务的播放前缀与挂载路径相同，只会命中其中一个任务的清单；请为不同任务使用不同前缀或挂载路径。
- ARMv7 为 `GOARM=7`（v7 指令集），不面向 ARMv6 设备。镜像内是 `CGO_ENABLED=0` 的纯静态 Go 二进制，不依赖发行版的 glibc/musl 动态库；实际 QEMU 构建与真机运行请以你的 Actions / 设备为准。
- 远端文件的变更检测依赖夸克返回的 `fid/size/updated_at`；若上游改内容却不改这些字段，旁挂不会自动重新下载。可删除对应本地文件后重跑（或等待清单清理后重新同步）。
- 实时日志仅在运行结束后写入运行历史；运行中界面显示状态，结束后可查看完整日志。
