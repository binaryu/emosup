#!/usr/bin/env bash
# emosup one-click installer
#
#   curl -fsSL https://raw.githubusercontent.com/binaryu/emosup/main/scripts/install.sh | sudo bash
#   sudo bash install.sh install|update|uninstall|status|restart
#
# Env: EMOSUP_REPO EMOSUP_INSTALL_DIR EMOSUP_VERSION EMOSUP_PORT EMOSUP_PROXY
set -euo pipefail

REPO="${EMOSUP_REPO:-binaryu/emosup}"
INSTALL_DIR="${EMOSUP_INSTALL_DIR:-/opt/emosup}"
VERSION="${EMOSUP_VERSION:-}"
PORT="${EMOSUP_PORT:-}"
BUNDLE="${EMOSUP_BUNDLE:-}"
SERVICE_NAME="emosup"
KEEP_DATA=1
NO_SYSTEMD=0
NONINTERACTIVE="${EMOSUP_NONINTERACTIVE:-0}"
EMOSUP_PROXY="${EMOSUP_PROXY:-}"

GITHUB_API="https://api.github.com/repos/${REPO}"
GITHUB_RELEASES="https://github.com/${REPO}/releases"

GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
NC='\033[0m'

log()  { echo -e "${GREEN}[emosup]${NC} $*"; }
warn() { echo -e "${YELLOW}[emosup]${NC} $*"; }
err()  { echo -e "${RED}[emosup]${NC} $*" >&2; }
die()  { err "$*"; exit 1; }

need_cmd() { command -v "$1" >/dev/null 2>&1 || die "缺少命令: $1"; }
is_root()  { [[ "$(id -u)" -eq 0 ]]; }

http_get() {
  local url="$1" out="${2:-}"
  if command -v curl >/dev/null 2>&1; then
    if [[ -n "$out" ]]; then curl -fsSL --retry 3 -o "$out" "$url"
    else curl -fsSL --retry 3 "$url"; fi
  elif command -v wget >/dev/null 2>&1; then
    if [[ -n "$out" ]]; then wget -qO "$out" "$url"
    else wget -qO- "$url"; fi
  else
    die "需要 curl 或 wget"
  fi
}

proxy_github_url() {
  local url="$1"
  if [[ -z "$EMOSUP_PROXY" || "$EMOSUP_PROXY" == "0" ]]; then
    echo "$url"
    return
  fi
  local proxy_prefix="${EMOSUP_PROXY}"
  if [[ "$EMOSUP_PROXY" == "1" ]]; then
    proxy_prefix="https://gh-proxy.com/"
  fi
  [[ "$proxy_prefix" == */ ]] || proxy_prefix="${proxy_prefix}/"
  echo "${proxy_prefix}${url}"
}

detect_arch() {
  case "$(uname -m)" in
    x86_64|amd64)  echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) die "不支持的架构: $(uname -m)（仅 linux amd64/arm64）" ;;
  esac
}

detect_os() {
  local o
  o="$(uname -s | tr '[:upper:]' '[:lower:]')"
  [[ "$o" == "linux" ]] || die "当前仅支持 Linux"
  echo "$o"
}

resolve_version() {
  if [[ -n "$BUNDLE" ]]; then
    if [[ -n "$VERSION" ]]; then
      echo "$VERSION"
    else
      echo "local"
    fi
    return
  fi
  if [[ -n "$VERSION" ]]; then
    echo "$VERSION"
    return
  fi
  local tag
  tag="$(http_get "$(proxy_github_url "${GITHUB_API}/releases/latest")" 2>/dev/null \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1 || true)"
  if [[ -z "$tag" ]]; then
    tag="$(http_get "$(proxy_github_url "${GITHUB_API}/releases?per_page=5")" 2>/dev/null \
      | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -1 || true)"
  fi
  [[ -n "$tag" ]] || die "无法获取版本，请: --version vX.Y.Z 或 EMOSUP_VERSION=..."
  echo "$tag"
}

download_and_extract() (
  local version="$1" arch="$2" dest="$3"
  local asset="emosup-linux-${arch}.tar.gz"
  local tmp stage=""
  tmp="$(mktemp -d)"
  trap 'rm -rf -- "$tmp"; if [[ -n "$stage" ]]; then rm -rf -- "$stage"; fi' EXIT

  if [[ -n "$BUNDLE" ]]; then
    [[ -f "$BUNDLE" ]] || { rm -rf "$tmp"; die "找不到 bundle: ${BUNDLE}"; }
    log "使用本地 bundle ${BUNDLE}"
    cp -- "$BUNDLE" "${tmp}/${asset}"
    if [[ -f "${BUNDLE}.sha256" ]]; then cp -- "${BUNDLE}.sha256" "${tmp}/${asset}.sha256"; fi
  else
    local url="${GITHUB_RELEASES}/download/${version}/${asset}"
    local proxy_url
    proxy_url="$(proxy_github_url "$url")"
    log "下载 ${proxy_url}"
    if ! http_get "$proxy_url" "${tmp}/${asset}"; then
      rm -rf "$tmp"
      die "下载失败。请确认 Release ${version} 已发布且包含 ${asset}"
    fi

    http_get "$(proxy_github_url "${url}.sha256")" "${tmp}/${asset}.sha256" || die "缺少 SHA256 校验文件，未更改安装"
  fi
  if [[ -f "${tmp}/${asset}.sha256" ]]; then
    local sum
    read -r sum _ < "${tmp}/${asset}.sha256" || [[ -n "$sum" ]]
    [[ "$sum" =~ ^[[:xdigit:]]{64}$ ]] || die "无效的 SHA256"
    (cd "$tmp" && printf '%s  %s\n' "$sum" "$asset" | sha256sum -c -) || die "校验和失败，未更改安装"
  fi
  tar --no-same-owner --no-same-permissions -xzf "${tmp}/${asset}" -C "$tmp"
  local extracted="${tmp}/emosup-linux-${arch}" file rel
  [[ -d "$extracted" ]] || extracted="${tmp}/emosup"
  [[ -s "$extracted/emosup-server" && -x "$extracted/emosup-server" && -s "$extracted/frontend/index.html" && -d "$extracted/frontend/assets" ]] || die "升级包缺少程序或前端"
  [[ -z "$(find "$extracted" ! -type d ! -type f -print -quit)" ]] || die "升级包包含非常规文件"
  local -a assets=("$extracted"/frontend/assets/*) files=()
  [[ -f "${assets[0]}" ]] || die "升级包无前端资源"
  for file in "${assets[@]}"; do files+=("${file#"$extracted"/}"); done
  for rel in config.example.json emosup.service install.sh README.txt; do
    if [[ -f "$extracted/$rel" ]]; then files+=("$rel"); fi
  done
  printf '%s\n' "$version" > "$extracted/VERSION"
  files+=(frontend/index.html VERSION emosup-server)

  mkdir -p -- "$dest"
  for rel in frontend frontend/assets; do
    [[ ! -L "$dest/$rel" ]] || die "安装目标不能是符号链接: $rel"
    mkdir -p -- "$dest/$rel"
  done
  stage="$(mktemp -d -- "$dest/.emosup-update-XXXXXXXX")"
  for rel in "${files[@]}"; do
    [[ -f "$extracted/$rel" && ! -L "$dest/$rel" && ( ! -e "$dest/$rel" || -f "$dest/$rel" ) ]] || die "安装目标无效: $rel"
    install -Dm644 -- "$extracted/$rel" "$stage/$rel"
    if [[ "$rel" == emosup-server || "$rel" == install.sh ]]; then chmod 755 "$stage/$rel"; fi
  done
  # Only release-owned files, atomically replaced on the target filesystem.
  # data, env and unrelated files never move (including a live SQLite WAL).
  for rel in "${files[@]}"; do mv -fT -- "$stage/$rel" "$dest/$rel"; done
  mkdir -p -- "$dest/data/downloads"
  log "已安装到 ${dest}（版本 ${version}）"
)

write_env_file() {
  local dest="$1"
  local envf="${dest}/emosup.env"
  if [[ -f "$envf" ]]; then
    log "保留已有环境文件 ${envf}"
    sync_env_port "$dest"
    return
  fi
  : "${PORT:=8080}"
  cat > "$envf" <<EOF
# emosup 运行环境（systemd EnvironmentFile）
EMOSUP_DATA_DIR=${dest}/data
EMOSUP_FRONTEND_DIST=${dest}/frontend
EMOSUP_HOST=0.0.0.0
EMOSUP_PORT=${PORT}
# 本地媒体根目录（可选；也可在面板「系统配置 → 本地媒体」设置）
# EMOSUP_LOCAL_ROOT=/path/to/your/media
EOF
  log "已写入 ${envf}"
}

install_systemd() {
  local dest="$1"
  if (( NO_SYSTEMD )); then return 1; fi
  if ! command -v systemctl >/dev/null 2>&1; then
    warn "无 systemd，跳过服务注册。手动: cd ${dest} && ./emosup-server"
    return 1
  fi
  if ! is_root; then
    warn "非 root，跳过 systemd。手动: cd ${dest} && ./emosup-server"
    return 1
  fi

  cat > "/etc/systemd/system/${SERVICE_NAME}.service" <<EOF
[Unit]
Description=emosup — OpenList / local media → Emos upload panel
Documentation=https://github.com/${REPO}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${dest}
ExecStart=${dest}/emosup-server
Restart=on-failure
RestartSec=3
LimitNOFILE=65535
# All EMOSUP_* variables come from emosup.env. Do NOT hardcode Environment=
# here: systemd gives it priority over EnvironmentFile, which would silently
# ignore edits to emosup.env.
EnvironmentFile=-${dest}/emosup.env

[Install]
WantedBy=multi-user.target
EOF

  systemctl daemon-reload
  systemctl enable "${SERVICE_NAME}"
  systemctl restart "${SERVICE_NAME}"
  log "systemd 已启用: systemctl status ${SERVICE_NAME}"
  return 0
}

owns_unit() {
  (( ! NO_SYSTEMD )) && is_root && [[ -f "/etc/systemd/system/${SERVICE_NAME}.service" ]] &&
    grep -Fxq "WorkingDirectory=${INSTALL_DIR}" "/etc/systemd/system/${SERVICE_NAME}.service"
}

stop_service() {
  if owns_unit; then systemctl stop "$SERVICE_NAME"; fi
  # Never match an arbitrary command line or kill a process from another install.
  local pid exe
  while read -r pid; do
    [[ -n "$pid" ]] || continue
    exe="$(readlink "/proc/$pid/exe" 2>/dev/null || true)"
    if [[ "${exe% (deleted)}" == "$INSTALL_DIR/emosup-server" ]]; then
      die "请先停止手动启动的服务 (PID $pid)，再卸载"
    fi
  done < <(pgrep -x emosup-server || true)
}

# Ask for listen port when interactive and not already set via --port / EMOSUP_PORT.
prompt_port() {
  if [[ -n "$PORT" ]]; then
    return
  fi
  # Preserve existing install port on update if emosup.env already has one.
  if [[ -f "${INSTALL_DIR}/emosup.env" ]]; then
    local existing
    existing="$(sed -n 's/^EMOSUP_PORT=//p' "${INSTALL_DIR}/emosup.env" | head -1 | tr -d '"' | tr -d "'")"
    if [[ "$existing" =~ ^[0-9]+$ ]] && (( existing >= 1 && existing <= 65535 )); then
      PORT="$existing"
      log "沿用已配置端口: ${PORT}"
      return
    fi
  fi

  local default_port=8080
  if [[ "$NONINTERACTIVE" == "1" ]]; then PORT="$default_port"; return; fi
  if [[ ! -t 0 ]]; then
    # Piped install (curl | bash): stdin is the script, not a TTY.
    # Try to read from /dev/tty so the user can still answer.
    if [[ -r /dev/tty ]] && [[ -w /dev/tty ]]; then
      local answer=""
      echo -en "${GREEN}[emosup]${NC} 请输入面板端口 [${default_port}]: " > /dev/tty || true
      read -r answer < /dev/tty || true
      answer="$(echo "${answer:-}" | tr -d '[:space:]')"
      if [[ -z "$answer" ]]; then
        PORT="$default_port"
      elif [[ "$answer" =~ ^[0-9]+$ ]] && (( answer >= 1 && answer <= 65535 )); then
        PORT="$answer"
      else
        warn "端口无效，使用默认 ${default_port}"
        PORT="$default_port"
      fi
      return
    fi
    PORT="$default_port"
    log "非交互环境，使用默认端口 ${PORT}"
    return
  fi

  local answer=""
  read -r -p "$(echo -e "${GREEN}[emosup]${NC} 请输入面板端口 [${default_port}]: ")" answer || true
  answer="$(echo "${answer:-}" | tr -d '[:space:]')"
  if [[ -z "$answer" ]]; then
    PORT="$default_port"
  elif [[ "$answer" =~ ^[0-9]+$ ]] && (( answer >= 1 && answer <= 65535 )); then
    PORT="$answer"
  else
    warn "端口无效，使用默认 ${default_port}"
    PORT="$default_port"
  fi
}

prompt_proxy() {
  if [[ -n "$EMOSUP_PROXY" ]]; then
    return
  fi
  if [[ "$NONINTERACTIVE" == "1" ]]; then EMOSUP_PROXY=0; return; fi
  if [[ ! -t 0 ]]; then
    if [[ -r /dev/tty ]] && [[ -w /dev/tty ]]; then
      local answer=""
      echo -en "${GREEN}[emosup]${NC} 是否使用国内代理加速 GitHub 下载？[y/N]: " > /dev/tty || true
      read -r answer < /dev/tty || true
      case "$(echo "${answer:-}" | tr '[:upper:]' '[:lower:]')" in
        y|yes|1) EMOSUP_PROXY="1" ;;
        *)       EMOSUP_PROXY="0" ;;
      esac
      return
    fi
    EMOSUP_PROXY="0"
    return
  fi
  local answer=""
  read -r -p "$(echo -e "${GREEN}[emosup]${NC} 是否使用国内代理加速 GitHub 下载？[y/N]: ")" answer || true
  case "$(echo "${answer:-}" | tr '[:upper:]' '[:lower:]')" in
    y|yes|1) EMOSUP_PROXY="1" ;;
    *)       EMOSUP_PROXY="0" ;;
  esac
}

# Update EMOSUP_PORT in env file if the file already existed with another port.
sync_env_port() {
  local dest="$1"
  local envf="${dest}/emosup.env"
  [[ -f "$envf" ]] || return 0
  if grep -q '^EMOSUP_PORT=' "$envf"; then
    sed -i "s|^EMOSUP_PORT=.*|EMOSUP_PORT=${PORT}|" "$envf"
  else
    echo "EMOSUP_PORT=${PORT}" >> "$envf"
  fi
}

cmd_install() {
  need_cmd tar
  need_cmd uname
  local arch version
  detect_os >/dev/null
  arch="$(detect_arch)"
  version="$(resolve_version)"
  prompt_port
  prompt_proxy
  log "架构=${arch} 版本=${version} 目录=${INSTALL_DIR} 端口=${PORT}${EMOSUP_PROXY:+ 代理=${EMOSUP_PROXY}}"

  if [[ -x "${INSTALL_DIR}/emosup-server" ]]; then
    warn "检测到已有安装，仅更新程序文件；保留 data/、环境文件及自建文件"
  fi

  download_and_extract "$version" "$arch" "$INSTALL_DIR"
  write_env_file "$INSTALL_DIR"
  sync_env_port "$INSTALL_DIR"

  if install_systemd "$INSTALL_DIR"; then
    sleep 1
    if systemctl is-active --quiet "${SERVICE_NAME}"; then
      log "部署成功"
      log "  面板: http://0.0.0.0:${PORT}"
      log "  账号: admin / admin （请尽快修改密码）"
    else
      warn "服务未 active，日志: journalctl -u ${SERVICE_NAME} -n 50 --no-pager"
    fi
  else
    log "前台运行: cd ${INSTALL_DIR} && ./emosup-server"
    log "  面板: http://127.0.0.1:${PORT}  账号: admin / admin"
  fi
}

cmd_update() {
  [[ -d "$INSTALL_DIR" && -x "${INSTALL_DIR}/emosup-server" ]] \
    || die "未找到安装: ${INSTALL_DIR}，请先 install"
  log "更新 emosup …"
  cmd_install
}

cmd_uninstall() {
  log "卸载 emosup → ${INSTALL_DIR}"
  [[ -f "$INSTALL_DIR/VERSION" && -x "$INSTALL_DIR/emosup-server" ]] || die "不是已知的安装目录"
  stop_service
  if owns_unit; then
    systemctl disable "${SERVICE_NAME}" 2>/dev/null || true
    rm -f "/etc/systemd/system/${SERVICE_NAME}.service"
    systemctl daemon-reload 2>/dev/null || true
    log "已移除 systemd unit"
  fi

  rm -f -- "$INSTALL_DIR/emosup-server" "$INSTALL_DIR/VERSION" "$INSTALL_DIR/install.sh" "$INSTALL_DIR/config.example.json" "$INSTALL_DIR/emosup.service" "$INSTALL_DIR/README.txt"
  if [[ ! -L "$INSTALL_DIR/frontend" ]]; then rm -f -- "$INSTALL_DIR/frontend/index.html"; fi
  if [[ "$KEEP_DATA" -eq 0 ]]; then rm -rf -- "$INSTALL_DIR/data"; fi
  log "已移除程序。环境文件、自建文件和静态资源保留在 $INSTALL_DIR；--purge-data 才会删除 data/"
}

cmd_status() {
  if [[ -f "${INSTALL_DIR}/VERSION" ]]; then
    log "版本: $(cat "${INSTALL_DIR}/VERSION")"
  else
    warn "未安装或缺少 VERSION"
  fi
  log "目录: ${INSTALL_DIR}"
  if command -v systemctl >/dev/null 2>&1 && systemctl cat "${SERVICE_NAME}" &>/dev/null; then
    systemctl status "${SERVICE_NAME}" --no-pager || true
  elif pgrep -f "${INSTALL_DIR}/emosup-server" >/dev/null 2>&1; then
    log "进程: $(pgrep -af "${INSTALL_DIR}/emosup-server" | head -1)"
  else
    warn "未在运行"
  fi
}

cmd_restart() {
  if command -v systemctl >/dev/null 2>&1 && is_root && systemctl cat "${SERVICE_NAME}" &>/dev/null; then
    systemctl restart "${SERVICE_NAME}"
    systemctl status "${SERVICE_NAME}" --no-pager || true
  else
    die "需要已安装的 systemd 服务 + root"
  fi
}

usage() {
  cat <<EOF
emosup 安装脚本

用法:
  $0 install   [--no-systemd] [--dir DIR] [--version TAG] [--port PORT] [--proxy URL|1]
  $0 install   [--bundle /path/to/emosup-linux-amd64.tar.gz] [--dir DIR] [--port PORT]
  $0 update    [--dir DIR] [--version TAG] [--port PORT] [--bundle FILE] [--proxy URL|1]
  $0 uninstall [--dir DIR] [--keep-data|--purge-data]
  $0 status    [--dir DIR]
  $0 restart

一键安装最新版（会询问端口，默认 8080）:
  curl -fsSL https://raw.githubusercontent.com/${REPO}/main/scripts/install.sh | sudo bash

指定端口 / 版本:
  curl -fsSL .../install.sh | sudo bash -s -- install --port 9090 --version v1.0.0

非交互（跳过询问）:
  curl -fsSL .../install.sh | sudo EMOSUP_PORT=9090 EMOSUP_NONINTERACTIVE=1 bash

国内代理（加速 GitHub 下载）:
  curl -fsSL .../install.sh | sudo EMOSUP_PROXY=1 bash              # 使用 gh-proxy.com
  curl -fsSL .../install.sh | sudo EMOSUP_PROXY=https://gh-proxy.com/ bash
  curl -fsSL .../install.sh | sudo bash -s -- install --proxy 1

更新 / 卸载:
  sudo bash install.sh update
  sudo bash install.sh uninstall --keep-data
EOF
}

main() {
  local action="${1:-install}"
  shift || true

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --dir)      INSTALL_DIR="$2"; shift 2 ;;
      --version)  VERSION="$2"; shift 2 ;;
      --port)     PORT="$2"; shift 2 ;;
      --bundle)   BUNDLE="$2"; shift 2 ;;
      --proxy)    EMOSUP_PROXY="$2"; shift 2 ;;
      --keep-data) KEEP_DATA=1; shift ;;
      --no-systemd) NO_SYSTEMD=1; shift ;;
      --purge-data) KEEP_DATA=0; shift ;;
      -y|--yes)   NONINTERACTIVE=1; shift ;;
      -h|--help)  usage; exit 0 ;;
      *)          die "未知选项: $1" ;;
    esac
  done
  INSTALL_DIR="$(realpath -m -- "$INSTALL_DIR")"
  [[ "$INSTALL_DIR" != / ]] || die "不能使用根目录安装"
  if [[ -n "$PORT" ]]; then [[ "$PORT" =~ ^[0-9]{1,5}$ ]] && (( 10#$PORT >= 1 && 10#$PORT <= 65535 )) || die "无效端口"; fi

  case "$action" in
    install|"")   cmd_install ;;
    update)       cmd_update ;;
    uninstall|remove) cmd_uninstall ;;
    status)       cmd_status ;;
    restart)      cmd_restart ;;
    help|-h|--help) usage ;;
    *) usage; die "未知命令: $action" ;;
  esac
}

main "$@"
