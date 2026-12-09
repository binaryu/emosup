# emosup

OpenList / 本地文件 → Emos 异步转存面板。

## 特性

- **多源扫描** — OpenList 网盘与本机目录，递归子目录、多文件勾选
- **BT 下载** — 对接 qBittorrent 4/5 WebUI，自动刷新、磁力/链接提交、暂停/继续；下载完成后按文件扫描转存，关联扫描和上传任务，强制保留做种文件
- **缓存管理** — 下载缓存目录可视化，识别孤儿/临时分片/任务引用文件，批量清理
- **TMDB 匹配** — 搜片名取 ID，进目录自动猜剧名
- **内建下载器** — 支持强 ETag 的源站可多线程分段、断点续传；无法验证文件版本时改用完整 GET，避免拼接不同版本
- **Emos 上传** — Google Drive 按服务端确认位置续传，OneDrive 按 320 KiB 对齐分片，R2 单对象整文件 PUT，multipart 按已确认的 ETag 续传
- **文件名解析** — `S01E02`、`[Show][25][BIG5][1080P]`、`入青云01.mp4`、`EP03`、`第04集`、`Season II` 等
- **实时进度** — 每秒采样传给 HTTP 的字节估算速度（含重传，不是网卡瞬时带宽）；上传进度只累计服务端确认的字节。R2 大文件可有速度而进度暂时为 0
- **SQLite 存储** — 任务进度高频写入不再卡在 JSON 文件上
- **面板内一键升级** — 检查 GitHub 最新版，下载校验后自动替换并重启（保留 data/ 与 emosup.env）
- **一键二进制部署** — 安装 / 更新 / 卸载脚本 + systemd

## 快速开始

```bash

curl -fsSL https://raw.githubusercontent.com/binaryu/emosup/main/scripts/install.sh | sudo bash
```

打开 `http://服务器IP:端口`，默认账号 **`admin` / `admin`**（请立刻改密码）。

### 上传到 Google Drive

在 **系统配置 → Emos 后端 → 存储位置** 选择 **Google Drive**，保存后再创建任务。需要有权使用该存储的 Emos Token，不需要填写个人 Google 账号或 OAuth 凭据。已有任务沿用创建时的存储位置。

面板使用 Emos 签发的上传会话。断线后先查询 Drive 已收到的字节，再从下一个字节继续；已上传的部分不计入本次速度。只有 Drive 确认整个文件后，才向 Emos 保存媒体记录。若会话过期，重试任务会重新申请会话。

### 从 v1.4.4 及以前升级到 v1.5.1

先停止服务并备份实际的 `EMOSUP_DATA_DIR`、`emosup.env` 和自建文件；不要只复制运行中的 `emosup.db`，它可能还有 WAL。**不要用旧版面板或安装目录中旧的 install.sh 执行本次升级**：旧程序会清理安装目录。Linux 二进制部署请使用本版脚本（自定义安装需补上 `--dir 实际目录`）：

```bash
curl -fsSL https://raw.githubusercontent.com/binaryu/emosup/v1.5.1/scripts/install.sh -o /tmp/emosup-v1.5.1-install.sh
sudo bash /tmp/emosup-v1.5.1-install.sh update --version v1.5.1
```

已有非 systemd 部署可加 `--no-systemd`，升级后手动重启。Docker 部署更新镜像并重建容器，不使用 install.sh。回退时先停服务，再恢复一套匹配的旧程序和升级前的数据备份。已经由旧版本上报成功的 R2 对象不会自动修复；如发现截断，请从保留的原文件重新上传。

### 常用命令

```bash
# 安装指定版本
curl -fsSL https://raw.githubusercontent.com/binaryu/emosup/main/scripts/install.sh \
  | sudo bash -s -- install --version v1.0.0

# 用本地打包产物安装（适合先部署测试版，不依赖已发布的 Release）
sudo bash scripts/install.sh install --bundle /path/to/emosup-linux-amd64.tar.gz

# 装到自定义目录
sudo bash install.sh install --dir /home/user/emosup --port 8080

# 更新到最新版（保留 data/）
sudo bash /opt/emosup/install.sh update
# 或
curl -fsSL https://raw.githubusercontent.com/binaryu/emosup/main/scripts/install.sh \
  | sudo bash -s -- update

# 状态 / 重启
sudo bash /opt/emosup/install.sh status
sudo systemctl restart emosup
sudo journalctl -u emosup -f

# 卸载（保留数据）
sudo bash /opt/emosup/install.sh uninstall --keep-data
# 显式删除安装目录下的 data/，不可恢复
sudo bash /opt/emosup/install.sh uninstall --purge-data
```

### 安装后目录

```
/opt/emosup/
├── emosup-server      # 主程序
├── frontend/          # 面板静态资源
├── data/              # SQLite + 下载缓存（更新时保留）
│   ├── emosup.db
│   └── downloads/
├── emosup.env         # 环境变量（端口、目录等）
├── VERSION
└── install.sh
```

编辑 `/opt/emosup/emosup.env` 后执行 `sudo systemctl restart emosup`：

| 变量 | 说明 | 默认 |
|------|------|------|
| `EMOSUP_PORT` | 监听端口 | `8080` |
| `EMOSUP_HOST` | 监听地址 | `0.0.0.0` |
| `EMOSUP_DATA_DIR` | 数据目录 | `/opt/emosup/data` |
| `EMOSUP_FRONTEND_DIST` | 前端目录 | `/opt/emosup/frontend` |
| `EMOSUP_LOCAL_ROOT` | 本地浏览根目录（可选） | 面板配置 / downloads |
| `EMOSUP_DOWNLOADS_DIR` | 下载缓存目录（可选） | 面板配置 download_dir |
| `EMOSUP_DOWNLOADS_HOST` | 下载缓存宿主机路径（Docker 映射用） | 同容器内路径 |

本地媒体目录也可在面板 **系统配置 → 本地媒体** 里改，无需改环境变量。

### 面板内自动升级

「系统配置 → 关于与升级」可一键升级：自动检测 GitHub 最新 Release、下载并校验 SHA256、替换程序文件（保留 `data/` 与 `emosup.env`）后重启服务。

- 适用于 `install.sh` 部署的目录（systemd 或手动运行均可）
- Docker 部署请在宿主机执行 `docker compose pull && docker compose up -d`（面板内升级会给出提示并拒绝）
- 国内网络可在安装时通过 `EMOSUP_PROXY=1` 走 gh-proxy 加速（面板升级同样生效）

### 不装 systemd、手动跑

```bash
# 从 GitHub Releases 下载 emosup-linux-amd64.tar.gz 后：
tar -xzf emosup-linux-amd64.tar.gz
cd emosup-linux-amd64
./emosup-server
```

---

## Docker 部署（可选）

```bash
wget https://raw.githubusercontent.com/binaryu/emosup/main/docker-compose.yaml

cat > .env << EOF
EMOSUP_PORT=8080
EMOSUP_DATA_DIR=./data
EMOSUP_MEDIA_DIR=/path/to/your/media
TZ=Asia/Shanghai
EOF

docker compose up -d
```

| 用途 | 宿主机 | 容器 |
|------|--------|------|
| 应用数据 | `EMOSUP_DATA_DIR` | `/app/backend/data` |
| 下载缓存 | （在 data 卷内） | `.../downloads` |
| 本地媒体 | `EMOSUP_MEDIA_DIR` | `/media` |

Docker 的本地媒体根目录默认固定为容器内 `/media`（面板里改无效，因为环境变量优先）；如需换容器内路径，在 `.env` 中加一行 `EMOSUP_LOCAL_ROOT=/other/path` 并保证该路径已挂载进容器。

---

## 配置项（面板）

| 分类 | 字段 | 说明 |
|------|------|------|
| 服务 | 监听地址 / 端口 | HTTP 绑定 |
| 本地媒体 | 浏览根目录 / 下载缓存 / 上传后保留本地文件 | 二进制扫本机片库；BT/PT 或留档时开启保留 |
| 登录认证 | 用户名 / 密码 / Token 有效期 | JWT（默认 admin/admin） |
| OpenList | 地址 / 账密 / Token | 网盘 |
| Emos | 地址 / Token / 存储位置 | 上传目标 |
| qBittorrent | WebUI 地址 / 账密 / 远端保存目录 / 路径映射 | 磁力/BT 下载与文件转存（「BT 下载」页） |
| Worker | 并发 / 线程 / 分片 / 重试 / TMDB Key / 自动调优 | 调度 |

保存后热更新（并发等无需重启进程）。

任务的「暂停调度」只阻止后续启动，不会中断已经进行的传输或保存；需要停止当前执行请使用「取消任务」。

**自动调优**（Worker → 自动调优，默认开启）：根据实测带宽（AIMD 拥塞控制式）与剩余磁盘空间，自动提高并行任务数、下载线程、上传分片与分片并发；只在用户设置值之上浮动，不会低于手动配置。

## qBittorrent 转存与路径映射

流程：**添加链接 → qB 下载完成 →「文件 / 转存」勾选视频、填写 TMDB → 确认扫描结果 → 加入任务队列**。BT 页每 3 秒刷新（隐藏页面时停止），可查看关联扫描、转存任务和路径检查结果。添加成功仅代表链接已提交，不代表新增数量或下载完成；刷新失败不会自动重发添加请求。

qB 和 emosup 必须能访问同一批文件。路径名称不同时，在系统配置中成对填写映射，例如：

| 配置 | 示例 |
|------|------|
| 本地媒体根目录 | `/media` |
| qB 远端保存路径 | `/downloads`，或留空使用 qB 默认值 |
| qB 远端路径前缀 | `/downloads` |
| 本机可见目录 | `/media/BT` |

这样 `/downloads/Show/S01E01.mkv` 会对应 `/media/BT/Show/S01E01.mkv`。映射**不会挂载、复制或创建远端目录**；Docker 需自行挂载同一数据目录。两端路径相同可不填映射，但文件仍必须位于本地媒体根目录内。保存配置后先测试连接，再到 BT 页检查种子路径。

- 仅扫描 qB 文件列表中的已完成、未跳过视频；校验本地文件长度，并记录种子 hash、文件索引及绝对路径。
- 重复扫描保留待确认结果和编辑；同一文件、同一目标已有任务时不重复入队。失败任务优先从队列重试；重新上传已完成 BT 任务会复用本地文件并重新获取上传凭据，不走网盘下载。
- BT 文件强制保留；自动清理、删除任务记录和缓存清理不会删除已识别的 BT 数据。面板的「移除」仅移除种子并停止做种，不删除文件、不取消转存任务。**物理删除仍需在 qB 中明确操作，删除前请确认没有未完成的转存。**
- 旧 BT 任务无法凭空补齐 hash/文件索引关联，但仍按 BT 来源保护本地文件。首次升级前建议备份 `data/emosup.db`；启动会增量添加关联字段，不重建已有数据。

## 外部依赖

| 服务 | 用途 | 必需 |
|------|------|------|
| OpenList | 网盘浏览与下载 | 网盘扫描时 |
| Emos API | 视频树 + 上传 | 是 |
| TMDB API | 片名搜索 | 推荐 |
| qBittorrent | 磁力/BT 下载（WebUI API） | 使用 BT 下载时 |

## 开发

```bash
git clone git@github.com:binaryu/emosup.git
cd emosup

cd backend && go run ./cmd/server
cd frontend && npm install && npx vite
```

前端 `http://localhost:5173`，后端 `http://localhost:8080`。

回归检查：

```bash
go test -race ./backend/...
cd frontend && npm test && npm run build
```

`frontend/tests/browser-fixture.mjs` 提供隔离的页面验收数据：在 `frontend/` 执行 `node tests/browser-fixture.mjs`，访问 `http://127.0.0.1:5187/tasks`。该服务仅监听本机，使用模拟 API 和测试登录态，不连接真实 Emos/qB、不会执行实际上传下载；Ctrl+C 退出。

## 目录结构

```
emosup/
├── backend/           # Go 服务
├── frontend/          # Vue 面板
├── scripts/
│   ├── install.sh     # 一键安装/更新/卸载
│   ├── emosup.service # systemd 模板
│   └── build-release.sh
├── docker-compose.yaml
└── Dockerfile
```
