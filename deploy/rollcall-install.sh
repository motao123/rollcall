#!/bin/sh
# Rollcall 服务端生产安装/更新脚本（Linux + systemd）
#
# 用法:
#   curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
#   curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.78.0
#   sudo sh deploy/rollcall-install.sh --help
#
# 行为概要:
#   - 仅 root、仅 Linux + systemd；按架构（amd64/arm64/armv7→arm/386）下载 release 资产。
#   - 默认解析 GitHub 最新 Release；可用 --version / ROLLCALL_VERSION 固定版本；
#     --base-url / ROLLCALL_RELEASE_BASE_URL 可指向镜像或 file:// 自测目录。
#   - 强制校验 SHA256SUMS 中对应架构 server 二进制，并检查 ELF 魔数与 -version；
#     任何校验失败都不会替换现有二进制。
#   - 安装布局: /opt/rollcall/rollcall-server、/etc/rollcall/rollcall.env、
#     /etc/systemd/system/rollcall-server.service、/var/lib/rollcall；用户/组 rollcall。
#   - 升级时旧二进制备份为 rollcall-server.prev，新版本启动/健康检查失败自动回滚；
#     首次安装失败停止并禁用服务。systemd 单元内嵌，不依赖仓库文件。
#   - 已存在的 /etc/rollcall/rollcall.env 不覆盖；首次安装随机生成管理员密码并打印一次。
#   - 检测到旧版布局（/opt/rollcall/data 有数据，或仅有 /etc/rollcall/server.env）时拒绝
#     自动切换，避免服务错误地以空数据目录启动；迁移说明见报错信息。
#   - 不使用 jq/python；不 source / eval 任何配置文件或下载内容；curl 下载不经过 shell。
#
# 测试: tools/install-test.sh（stub 化 root/systemd/网络）；ROLLCALL_INSTALL_TEST_ROOT
#       仅用于自动化测试（重定位系统路径并跳过 ELF 魔数检查），生产环境不要设置。
set -eu
umask 022

SCRIPT_VERSION="1.0.0"
GITHUB_REPO="motao123/rollcall"
DEFAULT_ADDR="127.0.0.1:19080"
DEFAULT_DATA_DIR="/var/lib/rollcall"
SERVICE="rollcall-server"
SERVICE_USER="rollcall"
SERVICE_GROUP="rollcall"
SERVICE_HOME="/opt/rollcall"

ENV_FILE_LOGICAL="/etc/rollcall/rollcall.env"
LEGACY_ENV_LOGICAL="/etc/rollcall/server.env"
BIN_LOGICAL="/opt/rollcall/rollcall-server"
LEGACY_DATA_LOGICAL="/opt/rollcall/data"
UNIT_LOGICAL="/etc/systemd/system/rollcall-server.service"

# 运行期状态 / 清理对象
ROOT=""
TEST_MODE=0
TMP_DIR=""
STAGE_BIN=""
TMP_ENV=""
TMP_UNIT=""
PREV_TMP=""
RESTORE_TMP=""
LOCK_HELD=0
LOCK_DIR=""
OPT_DIR=""
OPT_DIR_CREATED=0
INSTALL_DONE=0
HAVE_PREV=0
SERVICE_WAS_ACTIVE=0
SERVICE_WAS_ENABLED=0
EXISTING_BIN=0
EXISTING_VERSION=""
ENV_EXISTS=0
ENV_NEEDS_DATA_LINE=0
ENV_CREATED=0
ENV_CHANGED=0
UNIT_CHANGED=0
BINARY_REPLACED=0
NOOP=0
HEALTH_URL=""
HEALTH_INSECURE_TLS=0
TARGET_VERSION=""
PLANNED_TARGET=""
BINARY_ACTION="none"
EXPECTED_SHA=""
EXISTING_SHA=""
ADMIN_PASSWORD_VALUE=""
ADMIN_PASSWORD_SOURCE=""

log() { printf '%s\n' "[rollcall-install] $*"; }
warn() { printf '%s\n' "[rollcall-install] 警告: $*" >&2; }
die() { printf '%s\n' "[rollcall-install] 错误: $*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Rollcall 服务端生产安装/更新脚本（Linux + systemd，需要 root）

用法:
  curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
  curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.78.0
  sudo sh deploy/rollcall-install.sh [选项]

选项:
  --version <vX.Y.Z>    安装/更新到指定版本（默认解析 GitHub 最新 Release）
  --base-url <URL>      Release 资产基础地址（默认 GitHub Releases）。支持 https://、
                        http://、file://，可含 {version} 占位符。指定 --version 时
                        直接使用该地址（或替换占位符）；未指定版本且地址不含
                        {version} 时按“latest 镜像”直接读取 SHA256SUMS 与资产，
                        二进制自报版本即目标版本；否则先解析 GitHub 最新版本。
  -V, --script-version  只打印安装脚本版本
  -h, --help            显示本帮助
  注: --version 后跟 vX.Y.Z 表示安装目标版本；单独 `--version`（后面没有参数）
      等同 `--script-version`。

首次安装写入 /etc/rollcall/rollcall.env 的环境变量（已有 env 时不覆盖）:
  ROLLCALL_VERSION             同 --version（如 v1.78.0；latest 表示最新）
  ROLLCALL_RELEASE_BASE_URL    同 --base-url
  ROLLCALL_ADMIN_USER          初始管理员用户名（默认 admin）
  ROLLCALL_ADMIN_EMAIL         初始管理员邮箱（可选）
  ROLLCALL_ADMIN_PASSWORD      初始管理员密码（≥12 位；不设则随机生成 48 位）
  ROLLCALL_ADDR                监听地址（默认 127.0.0.1:19080）
  ROLLCALL_ALLOW_INSECURE      允许明文监听非回环地址（1/0/true/false）
  ROLLCALL_TRUSTED_PROXIES     可信反代网段（逗号分隔 CIDR）
  ROLLCALL_PANEL_LINK          对外访问地址（HTTPS 反代域名）
  ROLLCALL_TIMEZONE            时区（IANA 名，如 Asia/Shanghai）
  ROLLCALL_TLS_CERT            内置 TLS 证书路径（与 KEY 必须同时设置）
  ROLLCALL_TLS_KEY             内置 TLS 私钥路径
  ROLLCALL_AGENT_DIR           Agent 分发目录（启用面板「一条命令接入」）
  ROLLCALL_ALLOW_PRIVATE_PROBES / ROLLCALL_ALLOW_PRIVATE_NOTIFY /
  ROLLCALL_ALLOW_PRIVATE_OFFSITE / ROLLCALL_INSECURE_PROBE_TLS /
  ROLLCALL_UPDATE_CHECK        布尔开关（1/0/true/false）
  ROLLCALL_HEALTH_TIMEOUT      等待 /readyz 就绪的秒数（默认 30）
  ROLLCALL_DOWNLOAD_TIMEOUT    下载二进制的最长秒数（默认 600）
  ROLLCALL_INSTALL_TEST_ROOT   仅供自动化测试：把系统路径重定位到该目录并跳过 ELF 检查

安装布局:
  /opt/rollcall/rollcall-server                 服务端二进制（root:root 0755）
  /opt/rollcall/rollcall-server.prev            旧版本备份（升级时生成，自动回滚用）
  /etc/rollcall/rollcall.env                    配置（0600；首次生成，已存在不覆盖）
  /etc/rollcall/rollcall-server.service.bak     被替换的旧 systemd 单元备份
  /etc/systemd/system/rollcall-server.service   内嵌生成的 systemd 单元
  /var/lib/rollcall                             数据目录（rollcall:rollcall 0700）
  /run/rollcall-install.lock                    安装互斥锁（异常遗留时自动回收）

行为与失败处理:
  - 强制从 SHA256SUMS 校验对应架构的 server 二进制，再校验 ELF 与 -version。
  - 安装/更新后 enable 并启动/重启服务，等待 /readyz 返回 200 且版本匹配。
  - 升级失败自动用 .prev 回滚并重启（服务原本在运行）；首次安装失败停止并禁用服务，
    保留文件用于排查；任何失败都返回非 0 并提示 journalctl。
  - 同版本重跑：已安装且 env 存在时不下载、不替换；文件无变化且服务健康时跳过重启。
  - 升级保留 /var/lib/rollcall 数据与已有 env；同版本重跑不会打印已有密码。
  - 旧版布局（/opt/rollcall/data 非空，或仅有 /etc/rollcall/server.env）不会被自动改写：
    脚本在改动任何文件前拒绝执行，并给出迁移/兼容方式。
  - 需要 root、Linux + systemd、curl、sha256sum（或 shasum/openssl）、useradd/adduser。

示例:
  sudo ROLLCALL_ADMIN_PASSWORD='至少12位的强密码' sh deploy/rollcall-install.sh
  sudo sh deploy/rollcall-install.sh --version v1.78.0 \
    --base-url https://mirror.example.com/rollcall/v1.78.0
  sudo ROLLCALL_ADDR=0.0.0.0:19080 ROLLCALL_ALLOW_INSECURE=1 sh deploy/rollcall-install.sh
EOF
}

show_script_version() { printf 'rollcall-install.sh %s\n' "$SCRIPT_VERSION"; }

# ---------------------------------------------------------------------------
# 基础工具
# ---------------------------------------------------------------------------

cleanup() {
  if [ -n "${TMP_DIR:-}" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR" || true
  fi
  if [ -n "${STAGE_BIN:-}" ] && [ -e "$STAGE_BIN" ]; then
    rm -f "$STAGE_BIN" || true
  fi
  for _cleanup_f in "${TMP_ENV:-}" "${TMP_UNIT:-}" "${PREV_TMP:-}" "${RESTORE_TMP:-}"; do
    if [ -n "$_cleanup_f" ] && [ -e "$_cleanup_f" ]; then
      rm -f "$_cleanup_f" || true
    fi
  done
  if [ "${OPT_DIR_CREATED:-0}" = 1 ] && [ "${INSTALL_DONE:-0}" = 0 ] &&
    [ -n "${OPT_DIR:-}" ] && [ -d "$OPT_DIR" ]; then
    rmdir "$OPT_DIR" 2>/dev/null || true
  fi
  if [ "${LOCK_HELD:-0}" = 1 ] && [ -n "${LOCK_DIR:-}" ] && [ -d "$LOCK_DIR" ]; then
    rm -rf "$LOCK_DIR" || true
  fi
  return 0
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM HUP

has_control_chars() {
  printf '%s' "$1" | LC_ALL=C grep -q '[[:cntrl:]]'
}

valid_version() {
  case "$1" in
    v[0-9]*.[0-9]*.[0-9]*) ;;
    *) return 1 ;;
  esac
  printf '%s' "$1" | LC_ALL=C grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$'
}

normalize_bool() {
  # $1=变量名 $2=值；结果在 BOOL_RESULT
  case "$2" in
    1|t|T|TRUE|true|True) BOOL_RESULT=1 ;;
    0|f|F|FALSE|false|False) BOOL_RESULT=0 ;;
    *) die "$1 不是合法布尔值: $2（可用 1/0/true/false）" ;;
  esac
}

hash_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  else
    return 1
  fi
}

# env_file_value 读取 systemd EnvironmentFile 中最后一个同名变量（仅用于脚本自己读取
# ROLLCALL_ADDR/DATA/TLS 等简单值，不用于执行或展开文件内容）。支持双/单引号。
env_file_value() {
  awk -v key="$2" '
    BEGIN { found = 0; val = ""; dq = sprintf("%c", 34); sq = sprintf("%c", 39) }
    {
      line = $0
      sub(/\r$/, "", line)
      sub(/^[ \t]+/, "", line)
      if (line == "" || line ~ /^[#;]/) next
      if (index(line, key "=") == 1) {
        v = substr(line, length(key) + 2)
        sub(/^[ \t]+/, "", v)
        sub(/[ \t]+$/, "", v)
        if (length(v) >= 2) {
          c1 = substr(v, 1, 1)
          c2 = substr(v, length(v), 1)
          if ((c1 == dq && c2 == dq) || (c1 == sq && c2 == sq)) {
            v = substr(v, 2, length(v) - 2)
          }
        }
        val = v
        found = 1
      }
    }
    END { if (found) print val }
  ' "$1"
}

env_quote() {
  if printf '%s' "$1" | LC_ALL=C grep -Eq '^[A-Za-z0-9_./:@,+-]*$'; then
    printf '%s' "$1"
  else
    _eq=$(printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')
    printf '"%s"' "$_eq"
  fi
}

env_line() {
  _el=$(env_quote "$2")
  printf '%s=%s\n' "$1" "$_el"
}

dir_nonempty() {
  [ -d "$1" ] || return 1
  [ -n "$(ls -A "$1" 2>/dev/null || true)" ]
}

# ---------------------------------------------------------------------------
# 参数与输入
# ---------------------------------------------------------------------------

parse_args() {
  TARGET_VERSION=${ROLLCALL_VERSION:-}
  if [ "$TARGET_VERSION" = "latest" ]; then TARGET_VERSION=""; fi
  BASE_URL=${ROLLCALL_RELEASE_BASE_URL:-}

  while [ "$#" -gt 0 ]; do
    case "$1" in
      -h|--help)
        usage
        exit 0
        ;;
      -V|--script-version)
        show_script_version
        exit 0
        ;;
      --version)
        if [ "$#" -ge 2 ] && [ -n "${2:-}" ]; then
          case "$2" in
            -*) die "选项 --version 需要一个版本号（如 v1.78.0）；查看脚本版本请用 -V 或单独执行 --version" ;;
          esac
          TARGET_VERSION=$2
          shift 2
        elif [ "$#" -eq 1 ]; then
          show_script_version
          exit 0
        else
          die "选项 --version 需要一个版本号（如 v1.78.0）"
        fi
        ;;
      --version=*)
        TARGET_VERSION=${1#--version=}
        if [ -z "$TARGET_VERSION" ]; then die "选项 --version= 需要一个版本号"; fi
        shift
        ;;
      --base-url)
        if [ "$#" -lt 2 ] || [ -z "${2:-}" ]; then die "选项 --base-url 需要一个 URL"; fi
        BASE_URL=$2
        shift 2
        ;;
      --base-url=*)
        BASE_URL=${1#--base-url=}
        if [ -z "$BASE_URL" ]; then die "选项 --base-url= 需要一个 URL"; fi
        shift
        ;;
      --)
        shift
        if [ "$#" -gt 0 ]; then die "不支持位置参数: $1（--help 查看用法）"; fi
        ;;
      -*)
        die "未知选项: $1（--help 查看用法）"
        ;;
      *)
        die "不支持位置参数: $1（--help 查看用法）"
        ;;
    esac
  done

  if [ "$TARGET_VERSION" = "latest" ]; then TARGET_VERSION=""; fi
  CUSTOM_BASE=0
  BASE_HAS_PLACEHOLDER=0
  if [ -n "$BASE_URL" ]; then
    CUSTOM_BASE=1
    case "$BASE_URL" in
      *'{version}'*) BASE_HAS_PLACEHOLDER=1 ;;
    esac
  fi
}

collect_env_inputs() {
  ENV_ADDR=${ROLLCALL_ADDR:-}
  ENV_ALLOW_INSECURE=${ROLLCALL_ALLOW_INSECURE:-}
  ENV_TRUSTED_PROXIES=${ROLLCALL_TRUSTED_PROXIES:-}
  ENV_PANEL_LINK=${ROLLCALL_PANEL_LINK:-}
  ENV_TIMEZONE=${ROLLCALL_TIMEZONE:-}
  ENV_TLS_CERT=${ROLLCALL_TLS_CERT:-}
  ENV_TLS_KEY=${ROLLCALL_TLS_KEY:-}
  ENV_AGENT_DIR=${ROLLCALL_AGENT_DIR:-}
  ENV_ALLOW_PRIVATE_PROBES=${ROLLCALL_ALLOW_PRIVATE_PROBES:-}
  ENV_ALLOW_PRIVATE_NOTIFY=${ROLLCALL_ALLOW_PRIVATE_NOTIFY:-}
  ENV_ALLOW_PRIVATE_OFFSITE=${ROLLCALL_ALLOW_PRIVATE_OFFSITE:-}
  ENV_INSECURE_PROBE_TLS=${ROLLCALL_INSECURE_PROBE_TLS:-}
  ENV_UPDATE_CHECK=${ROLLCALL_UPDATE_CHECK:-}
  ENV_ADMIN_USER_INPUT=${ROLLCALL_ADMIN_USER:-}
  ENV_ADMIN_EMAIL_INPUT=${ROLLCALL_ADMIN_EMAIL:-}
  ENV_ADMIN_PASSWORD_INPUT=${ROLLCALL_ADMIN_PASSWORD:-}
  # 初始密码已读入变量，后续 curl/useradd 等子进程不必继承它。
  unset ROLLCALL_ADMIN_PASSWORD

  OVERRIDE_ENV_PRESENT=0
  for _v in "$ENV_ADDR" "$ENV_ALLOW_INSECURE" "$ENV_TRUSTED_PROXIES" "$ENV_PANEL_LINK" \
    "$ENV_TIMEZONE" "$ENV_TLS_CERT" "$ENV_TLS_KEY" "$ENV_AGENT_DIR" \
    "$ENV_ALLOW_PRIVATE_PROBES" "$ENV_ALLOW_PRIVATE_NOTIFY" "$ENV_ALLOW_PRIVATE_OFFSITE" \
    "$ENV_INSECURE_PROBE_TLS" "$ENV_UPDATE_CHECK" "$ENV_ADMIN_USER_INPUT" \
    "$ENV_ADMIN_EMAIL_INPUT" "$ENV_ADMIN_PASSWORD_INPUT"; do
    if [ -n "$_v" ]; then OVERRIDE_ENV_PRESENT=1; fi
  done
}

need_root() {
  [ "$(id -u)" = "0" ] ||
    die "请使用 root 运行（例如：curl -fsSL <脚本地址> | sudo sh，或 sudo sh $0 ...）"
}

setup_paths() {
  ROOT=${ROLLCALL_INSTALL_TEST_ROOT:-}
  if [ -n "$ROOT" ]; then
    case "$ROOT" in
      /*) ;;
      *) die "ROLLCALL_INSTALL_TEST_ROOT 必须是以 / 开头的绝对路径" ;;
    esac
    while [ "${ROOT%/}" != "$ROOT" ]; do ROOT=${ROOT%/}; done
    [ -n "$ROOT" ] || die "ROLLCALL_INSTALL_TEST_ROOT 不能是 /"
    [ -d "$ROOT" ] || die "ROLLCALL_INSTALL_TEST_ROOT 不存在: $ROOT"
    if has_control_chars "$ROOT"; then die "ROLLCALL_INSTALL_TEST_ROOT 含控制字符"; fi
    TEST_MODE=1
  fi

  OPT_DIR="$ROOT/opt/rollcall"
  BIN="$OPT_DIR/rollcall-server"
  BIN_PREV="$BIN.prev"
  LEGACY_DATA_DIR="$OPT_DIR/data"
  ENV_DIR="$ROOT/etc/rollcall"
  ENV_FILE="$ENV_DIR/rollcall.env"
  LEGACY_ENV="$ENV_DIR/server.env"
  UNIT_BACKUP="$ENV_DIR/rollcall-server.service.bak"
  UNIT_DIR="$ROOT/etc/systemd/system"
  UNIT_FILE="$UNIT_DIR/rollcall-server.service"
  RUN_DIR="$ROOT/run"
  LOCK_DIR="$RUN_DIR/rollcall-install.lock"
  SYS_SYSTEMD_DIR="$ROOT/run/systemd/system"
}

detect_platform() {
  _os=$(uname -s 2>/dev/null || true)
  [ "$_os" = "Linux" ] ||
    die "仅支持 Linux（当前系统: ${_os:-未知}）；本脚本用于 systemd 部署，不支持 macOS/Windows/容器内无 systemd 场景"
  _m=$(uname -m 2>/dev/null || true)
  case "$_m" in
    x86_64|amd64) ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    armv7l|armv7|armv8l|armv6l|armv6|arm) ARCH=arm ;;
    i386|i486|i586|i686) ARCH=386 ;;
    *) die "不支持的 CPU 架构: ${_m:-未知}（支持 x86_64/amd64、aarch64/arm64、armv7l/arm、i386/i686）" ;;
  esac
  ASSET="rollcall-server-linux-$ARCH"
}

check_systemd() {
  command -v systemctl >/dev/null 2>&1 ||
    die "未找到 systemctl：本脚本只支持由 systemd 管理的 Linux（容器/OpenRC 等请使用官方镜像或手动部署）"
  [ -d "$SYS_SYSTEMD_DIR" ] ||
    die "未检测到运行中的 systemd（缺少 /run/systemd/system）：本脚本不会在无 systemd 的环境继续；容器请用官方镜像，其他 init 请手动部署"
  systemctl show -p Version --value >/dev/null 2>&1 ||
    die "systemctl 无法连接 systemd（systemd 未作为 PID 1 运行或 D-Bus/权限异常）；本脚本只支持 systemd"
}

check_requirements() {
  command -v curl >/dev/null 2>&1 || die "缺少 curl，无法下载发布资产（curl|sh 安装方式需要 curl）"
  if ! command -v sha256sum >/dev/null 2>&1 &&
    ! command -v shasum >/dev/null 2>&1 &&
    ! command -v openssl >/dev/null 2>&1; then
    die "缺少 SHA-256 工具（需要 sha256sum、shasum 或 openssl）"
  fi
  for _t in awk sed grep tr od mktemp cmp sync chmod chown cp mv rm mkdir cat head wc ls; do
    command -v "$_t" >/dev/null 2>&1 || die "缺少必需命令: $_t"
  done
  if ! command -v useradd >/dev/null 2>&1 && ! command -v adduser >/dev/null 2>&1; then
    die "缺少 useradd/adduser，无法创建系统用户 $SERVICE_USER"
  fi
}

validate_common_inputs() {
  if [ -n "$TARGET_VERSION" ]; then
    valid_version "$TARGET_VERSION" ||
      die "版本号格式无效: $TARGET_VERSION（请使用 vX.Y.Z，例如 v1.78.0）"
  fi

  if [ -n "$BASE_URL" ]; then
    while [ "${BASE_URL%/}" != "$BASE_URL" ]; do BASE_URL=${BASE_URL%/}; done
    case "$BASE_URL" in
      https://?*|http://?*|file://?*) ;;
      *) die "--base-url/ROLLCALL_RELEASE_BASE_URL 必须是 https://、http:// 或 file:// 地址: $BASE_URL" ;;
    esac
    if has_control_chars "$BASE_URL"; then die "base URL 含控制字符，拒绝使用"; fi
    case "$BASE_URL" in
      *' '*) die "base URL 不能包含空白字符: $BASE_URL" ;;
    esac
  fi

  HEALTH_TIMEOUT=${ROLLCALL_HEALTH_TIMEOUT:-30}
  case "$HEALTH_TIMEOUT" in
    ''|*[!0-9]*) die "ROLLCALL_HEALTH_TIMEOUT 必须是正整数秒: $HEALTH_TIMEOUT" ;;
  esac
  [ "$HEALTH_TIMEOUT" -ge 1 ] || die "ROLLCALL_HEALTH_TIMEOUT 必须 >= 1"

  DOWNLOAD_TIMEOUT=${ROLLCALL_DOWNLOAD_TIMEOUT:-600}
  case "$DOWNLOAD_TIMEOUT" in
    ''|*[!0-9]*) die "ROLLCALL_DOWNLOAD_TIMEOUT 必须是正整数秒: $DOWNLOAD_TIMEOUT" ;;
  esac
  [ "$DOWNLOAD_TIMEOUT" -ge 1 ] || die "ROLLCALL_DOWNLOAD_TIMEOUT 必须 >= 1"
}

init_temp_and_lock() {
  TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/rollcall-install.XXXXXX") ||
    die "无法创建临时目录（TMPDIR=${TMPDIR:-/tmp}）"
  chmod 0700 "$TMP_DIR" || die "无法设置临时目录权限: $TMP_DIR"

  mkdir -p "$RUN_DIR" 2>/dev/null || die "无法创建目录: $RUN_DIR"
  if mkdir "$LOCK_DIR" 2>/dev/null; then
    :
  else
    _oldpid=$(cat "$LOCK_DIR/pid" 2>/dev/null || true)
    if [ -z "$_oldpid" ]; then
      sleep 1
      _oldpid=$(cat "$LOCK_DIR/pid" 2>/dev/null || true)
    fi
    if [ -n "$_oldpid" ] && kill -0 "$_oldpid" 2>/dev/null; then
      die "另一个安装/更新进程正在运行（$LOCK_DIR，pid=$_oldpid）；确认无进程后可删除该目录再重试"
    fi
    log "回收异常中断遗留的安装锁: $LOCK_DIR"
    rm -rf "$LOCK_DIR"
    mkdir "$LOCK_DIR" 2>/dev/null || die "无法获取安装锁: $LOCK_DIR"
  fi
  printf '%s\n' "$$" >"$LOCK_DIR/pid" || die "无法写入安装锁: $LOCK_DIR/pid"
  LOCK_HELD=1
}

# ---------------------------------------------------------------------------
# 输入校验 / 环境文件 / 版本规划
# ---------------------------------------------------------------------------

validate_data_path() {
  case "$1" in
    /*) ;;
    *) die "ROLLCALL_DATA 必须是绝对路径: $1" ;;
  esac
  if has_control_chars "$1"; then die "ROLLCALL_DATA 含控制字符"; fi
  case "$1" in
    /|*/../*|*/..|*'/') die "ROLLCALL_DATA 不是合法目录: $1" ;;
    *[!A-Za-z0-9._/@+-]*) die "ROLLCALL_DATA 只允许字母、数字与 . _ / @ + -: $1" ;;
  esac
}

validate_string_value() {
  # $1=变量名 $2=值
  if has_control_chars "$2"; then
    die "$1 含控制字符（换行/制表等），拒绝写入配置"
  fi
}

generate_password() {
  _p=""
  if [ -r /dev/urandom ]; then
    _p=$(od -An -N 24 -tx1 /dev/urandom 2>/dev/null | tr -d '[:space:]')
  fi
  case "$_p" in
    ''|*[!0-9a-f]*) die "无法从 /dev/urandom 生成随机初始密码" ;;
  esac
  [ "${#_p}" -ge 32 ] || die "生成的随机密码长度异常"
  printf '%s' "$_p"
}

validate_addr_value() {
  # $1=label $2=addr
  if has_control_chars "$2"; then die "$1 含控制字符"; fi
  case "$2" in
    *[[:space:]]*) die "$1 不能包含空白字符: $2" ;;
  esac
  _port=${2##*:}
  case "$_port" in
    ''|*[!0-9]*) die "$1 必须包含端口（如 127.0.0.1:19080）: $2" ;;
  esac
  if [ "$_port" -lt 1 ] || [ "$_port" -gt 65535 ]; then
    die "$1 端口超出范围（1-65535）: $2"
  fi
}

plan_environment() {
  if [ "$ENV_EXISTS" = 1 ]; then
    if [ "$OVERRIDE_ENV_PRESENT" = 1 ]; then
      warn "已存在 $ENV_FILE_LOGICAL，保留现有配置：忽略本次传入的 ROLLCALL_ADDR/ROLLCALL_ADMIN_* 等安装期环境变量（手工编辑 env 后重启生效）"
    fi
    return 0
  fi

  ADDR_VALUE=$ENV_ADDR
  if [ -z "$ADDR_VALUE" ]; then ADDR_VALUE=$DEFAULT_ADDR; fi
  validate_addr_value ROLLCALL_ADDR "$ADDR_VALUE"

  for _pair in \
    "ROLLCALL_TRUSTED_PROXIES:$ENV_TRUSTED_PROXIES" \
    "ROLLCALL_PANEL_LINK:$ENV_PANEL_LINK" \
    "ROLLCALL_TIMEZONE:$ENV_TIMEZONE" \
    "ROLLCALL_TLS_CERT:$ENV_TLS_CERT" \
    "ROLLCALL_TLS_KEY:$ENV_TLS_KEY" \
    "ROLLCALL_AGENT_DIR:$ENV_AGENT_DIR" \
    "ROLLCALL_ADMIN_USER:$ENV_ADMIN_USER_INPUT" \
    "ROLLCALL_ADMIN_EMAIL:$ENV_ADMIN_EMAIL_INPUT" \
    "ROLLCALL_ADMIN_PASSWORD:$ENV_ADMIN_PASSWORD_INPUT"; do
    _name=${_pair%%:*}
    _value=${_pair#*:}
    validate_string_value "$_name" "$_value"
  done

  TLS_CERT_VALUE=$ENV_TLS_CERT
  TLS_KEY_VALUE=$ENV_TLS_KEY
  if [ -n "$TLS_CERT_VALUE" ] || [ -n "$TLS_KEY_VALUE" ]; then
    if [ -z "$TLS_CERT_VALUE" ] || [ -z "$TLS_KEY_VALUE" ]; then
      die "ROLLCALL_TLS_CERT 与 ROLLCALL_TLS_KEY 必须同时设置"
    fi
  fi

  ALLOW_INSECURE_VALUE=""
  if [ -n "$ENV_ALLOW_INSECURE" ]; then
    normalize_bool ROLLCALL_ALLOW_INSECURE "$ENV_ALLOW_INSECURE"
    ALLOW_INSECURE_VALUE=$BOOL_RESULT
  fi
  ALLOW_PRIVATE_PROBES_VALUE=""
  if [ -n "$ENV_ALLOW_PRIVATE_PROBES" ]; then
    normalize_bool ROLLCALL_ALLOW_PRIVATE_PROBES "$ENV_ALLOW_PRIVATE_PROBES"
    ALLOW_PRIVATE_PROBES_VALUE=$BOOL_RESULT
  fi
  ALLOW_PRIVATE_NOTIFY_VALUE=""
  if [ -n "$ENV_ALLOW_PRIVATE_NOTIFY" ]; then
    normalize_bool ROLLCALL_ALLOW_PRIVATE_NOTIFY "$ENV_ALLOW_PRIVATE_NOTIFY"
    ALLOW_PRIVATE_NOTIFY_VALUE=$BOOL_RESULT
  fi
  ALLOW_PRIVATE_OFFSITE_VALUE=""
  if [ -n "$ENV_ALLOW_PRIVATE_OFFSITE" ]; then
    normalize_bool ROLLCALL_ALLOW_PRIVATE_OFFSITE "$ENV_ALLOW_PRIVATE_OFFSITE"
    ALLOW_PRIVATE_OFFSITE_VALUE=$BOOL_RESULT
  fi
  INSECURE_PROBE_TLS_VALUE=""
  if [ -n "$ENV_INSECURE_PROBE_TLS" ]; then
    normalize_bool ROLLCALL_INSECURE_PROBE_TLS "$ENV_INSECURE_PROBE_TLS"
    INSECURE_PROBE_TLS_VALUE=$BOOL_RESULT
  fi
  UPDATE_CHECK_VALUE=""
  if [ -n "$ENV_UPDATE_CHECK" ]; then
    normalize_bool ROLLCALL_UPDATE_CHECK "$ENV_UPDATE_CHECK"
    UPDATE_CHECK_VALUE=$BOOL_RESULT
  fi

  TRUSTED_PROXIES_VALUE=$ENV_TRUSTED_PROXIES
  PANEL_LINK_VALUE=$ENV_PANEL_LINK
  TIMEZONE_VALUE=$ENV_TIMEZONE
  AGENT_DIR_VALUE=$ENV_AGENT_DIR

  ADMIN_USER_VALUE=$ENV_ADMIN_USER_INPUT
  if [ -z "$ADMIN_USER_VALUE" ]; then ADMIN_USER_VALUE="admin"; fi
  ADMIN_EMAIL_VALUE=$ENV_ADMIN_EMAIL_INPUT

  if [ -n "$ENV_ADMIN_PASSWORD_INPUT" ]; then
    [ "${#ENV_ADMIN_PASSWORD_INPUT}" -ge 12 ] ||
      die "ROLLCALL_ADMIN_PASSWORD 至少需要 12 位（当前 ${#ENV_ADMIN_PASSWORD_INPUT} 位）"
    ADMIN_PASSWORD_VALUE=$ENV_ADMIN_PASSWORD_INPUT
    ADMIN_PASSWORD_SOURCE=provided
  else
    ADMIN_PASSWORD_VALUE=$(generate_password) || exit 1
    ADMIN_PASSWORD_SOURCE=generated
  fi
}

inspect_existing() {
  ENV_EXISTS=0
  if [ -e "$ENV_FILE" ]; then
    [ -f "$ENV_FILE" ] || die "$ENV_FILE 存在但不是普通文件，拒绝继续"
    ENV_EXISTS=1
  fi

  DATA_DIR_LOGICAL=$DEFAULT_DATA_DIR
  ENV_NEEDS_DATA_LINE=0
  if [ "$ENV_EXISTS" = 1 ]; then
    _env_data=$(env_file_value "$ENV_FILE" ROLLCALL_DATA)
    if [ -n "$_env_data" ]; then
      DATA_DIR_LOGICAL=$_env_data
    else
      ENV_NEEDS_DATA_LINE=1
    fi
  fi
  while [ "${DATA_DIR_LOGICAL%/}" != "$DATA_DIR_LOGICAL" ]; do
    DATA_DIR_LOGICAL=${DATA_DIR_LOGICAL%/}
  done
  validate_data_path "$DATA_DIR_LOGICAL"
  DATA_DIR="$ROOT$DATA_DIR_LOGICAL"

  if [ -e "$LEGACY_ENV" ] && [ "$ENV_EXISTS" = 0 ]; then
    die "检测到旧版配置 $LEGACY_ENV_LOGICAL，但未找到 $ENV_FILE_LOGICAL。为避免丢失已有管理员凭据，本脚本不会自动迁移或覆盖旧布局。请先把凭据迁移到 $ENV_FILE_LOGICAL（至少包含 ROLLCALL_ADMIN_*，并设置 ROLLCALL_DATA），或按 docs/manual.md 手动升级；完成后重跑本脚本。"
  fi
  if [ -d "$LEGACY_DATA_DIR" ] && [ "$DATA_DIR_LOGICAL" != "$LEGACY_DATA_LOGICAL" ]; then
    if dir_nonempty "$LEGACY_DATA_DIR"; then
      if [ ! -d "$DATA_DIR" ] || ! dir_nonempty "$DATA_DIR"; then
        die "检测到旧版部署数据 $LEGACY_DATA_LOGICAL 非空，而当前数据目录 $DATA_DIR_LOGICAL 为空或不存在。为避免服务错误地以空数据启动，本脚本不会自动迁移。请先停服务并迁移数据到 $DATA_DIR_LOGICAL（chown rollcall:rollcall、chmod 0700），或在 $ENV_FILE_LOGICAL 中设置 ROLLCALL_DATA=$LEGACY_DATA_LOGICAL 后重跑。"
      fi
    fi
  fi
  # 已有 env 时先校验监听地址，配置有误就在下载/改动前失败。
  if [ "$ENV_EXISTS" = 1 ]; then
    resolve_health_target
  fi

  EXISTING_BIN=0
  EXISTING_VERSION=""
  if [ -e "$BIN" ] && [ ! -f "$BIN" ]; then
    die "$BIN 存在但不是普通文件，拒绝继续"
  fi
  if [ -f "$BIN" ]; then
    EXISTING_BIN=1
    if [ -x "$BIN" ]; then
      EXISTING_VERSION=$(binary_version "$BIN" || true)
      case "$EXISTING_VERSION" in
        *[!A-Za-z0-9._+-]*) EXISTING_VERSION="" ;;
      esac
    fi
  fi
  if [ -e "$UNIT_FILE" ] && [ ! -f "$UNIT_FILE" ]; then
    die "$UNIT_FILE 存在但不是普通文件，拒绝继续"
  fi
  if systemctl is-active --quiet "$SERVICE" 2>/dev/null; then
    SERVICE_WAS_ACTIVE=1
  else
    SERVICE_WAS_ACTIVE=0
  fi
  if systemctl is-enabled --quiet "$SERVICE" 2>/dev/null; then
    SERVICE_WAS_ENABLED=1
  else
    SERVICE_WAS_ENABLED=0
  fi
  ADMIN_ALREADY_EXISTS=0
  if [ -f "$DATA_DIR/admin-user.json" ]; then ADMIN_ALREADY_EXISTS=1; fi
}

binary_version() {
  "$1" -version 2>/dev/null | awk 'NR==1 {print $2}'
}

# ---------------------------------------------------------------------------
# 下载 / 版本解析 / 校验
# ---------------------------------------------------------------------------

curl_download() {
  # $1=url $2=输出文件 $3=最长秒数
  curl -fsSL --retry 3 --retry-delay 2 --connect-timeout 15 --max-time "$3" -o "$2" "$1"
}

curl_text() {
  # $1=url
  curl -fsSL --retry 3 --retry-delay 2 --connect-timeout 10 --max-time 30 "$1"
}

curl_redirect_effective() {
  # $1=url；输出跟随重定向后的最终 URL
  curl -fsSL --retry 3 --retry-delay 2 --connect-timeout 10 --max-time 30 \
    -o /dev/null -w '%{url_effective}' "$1"
}

resolve_latest_version() {
  _api_url="https://api.github.com/repos/$GITHUB_REPO/releases/latest"
  _latest=""
  if _api_body=$(curl_text "$_api_url" 2>/dev/null); then
    _latest=$(printf '%s' "$_api_body" |
      sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
  fi
  if ! valid_version "$_latest"; then
    _latest=""
    _eff=""
    _eff=$(curl_redirect_effective "https://github.com/$GITHUB_REPO/releases/latest" 2>/dev/null || true)
    _latest=$(printf '%s' "$_eff" |
      sed -n 's:.*/releases/tag/\([^/?#]*\).*:\1:p' | head -n 1)
    if ! valid_version "$_latest"; then
      _latest=$(printf '%s' "$_eff" |
        sed -n 's:.*/releases/download/\([^/?#]*\).*:\1:p' | head -n 1)
    fi
  fi
  if ! valid_version "$_latest"; then
    die "无法解析最新版本号（GitHub API 与 releases/latest 重定向均失败）。请用 --version vX.Y.Z 指定版本，或用 --base-url 指向镜像"
  fi
  LATEST_TAG=$_latest
}

asset_base_for_version() {
  _ver=$1
  if [ "$CUSTOM_BASE" = 1 ]; then
    case "$BASE_URL" in
      *'{version}'*)
        printf '%s' "$BASE_URL" | sed "s/{version}/$_ver/g"
        ;;
      *)
        printf '%s' "$BASE_URL"
        ;;
    esac
  else
    printf 'https://github.com/%s/releases/download/%s' "$GITHUB_REPO" "$_ver"
  fi
}

extract_expected_hash() {
  # $1=SHA256SUMS 文件 $2=资产名。退出码: 0 成功；3 找不到；4 重复
  awk -v want="$2" '
    BEGIN { found = 0 }
    {
      line = $0
      sub(/\r$/, "", line)
      n = split(line, fields, /[ \t]+/)
      if (n < 2) next
      f = fields[2]
      sub(/^\*/, "", f)
      sub(/^\.\//, "", f)
      if (f == want) {
        print tolower(fields[1])
        found++
      }
    }
    END {
      if (found == 0) exit 3
      if (found > 1) exit 4
    }
  ' "$1"
}

fetch_and_verify_release() {
  _sums_url="$ASSET_BASE/SHA256SUMS"
  _asset_url="$ASSET_BASE/$ASSET"
  _sums_file="$TMP_DIR/SHA256SUMS"

  log "下载校验和: $_sums_url"
  if ! curl_download "$_sums_url" "$_sums_file" 60; then
    die "下载 SHA256SUMS 失败: $_sums_url（版本 ${PLANNED_TARGET:-未知} 可能不存在、未发布 Linux 资产，或网络不可用）"
  fi
  [ -s "$_sums_file" ] || die "下载的 SHA256SUMS 为空: $_sums_url"

  _rc=0
  EXPECTED_SHA=$(extract_expected_hash "$_sums_file" "$ASSET") || _rc=$?
  if [ "$_rc" -eq 3 ]; then
    die "SHA256SUMS 中找不到 $ASSET 的校验和（版本 ${PLANNED_TARGET:-未知} 可能未发布该架构，或发布产物不完整）"
  elif [ "$_rc" -ne 0 ]; then
    die "SHA256SUMS 中 $ASSET 的条目重复或格式异常，拒绝继续"
  fi
  case "$EXPECTED_SHA" in
    ''|*[!0-9a-f]*) die "SHA256SUMS 中 $ASSET 的校验和格式无效，拒绝继续" ;;
  esac
  [ "${#EXPECTED_SHA}" -eq 64 ] || die "SHA256SUMS 中 $ASSET 的校验和不是 64 位十六进制，拒绝继续"

  log "下载二进制: $_asset_url（架构 $ARCH）"
  if ! curl_download "$_asset_url" "$STAGE_BIN" "$DOWNLOAD_TIMEOUT"; then
    die "下载二进制失败: $_asset_url（版本 ${PLANNED_TARGET:-未知} 可能不存在、资产未发布或网络不可用/超时）"
  fi
  [ -s "$STAGE_BIN" ] || die "下载的二进制为空: $_asset_url"

  _got=$(hash_file "$STAGE_BIN" | tr 'A-F' 'a-f') || die "无法计算下载文件的 SHA-256"
  case "$_got" in
    ''|*[!0-9a-f]*) die "计算下载文件的 SHA-256 失败" ;;
  esac
  if [ "$_got" != "$EXPECTED_SHA" ]; then
    die "SHA-256 校验失败: $ASSET 期望 $EXPECTED_SHA，实际 $_got（下载损坏、镜像/发布资产不一致或被篡改；未改动系统）"
  fi
  log "SHA-256 校验通过: $ASSET"

  if [ "$TEST_MODE" = 1 ]; then
    log "测试模式：跳过 ELF 魔数检查"
  else
    _magic=$(od -An -tx1 -N4 "$STAGE_BIN" | tr -d ' \n')
    [ "$_magic" = "7f454c46" ] ||
      die "下载的文件不是 Linux ELF 可执行文件（SHA-256 虽匹配，但资产类型错误）；未改动系统"
  fi

  chmod 0755 "$STAGE_BIN" || die "无法为暂存二进制设置执行权限: $STAGE_BIN"

  _gotv=$(binary_version "$STAGE_BIN" || true)
  if [ -n "$PLANNED_TARGET" ]; then
    if [ "$_gotv" != "$PLANNED_TARGET" ]; then
      die "下载的二进制版本（${_gotv:-未知}）与目标版本 $PLANNED_TARGET 不一致，已中止（未改动系统）"
    fi
    TARGET_VERSION=$PLANNED_TARGET
  else
    [ -n "$_gotv" ] || die "无法读取下载二进制的版本号（-version 无输出），已中止（未改动系统）"
    case "$_gotv" in
      *[!A-Za-z0-9._+-]*) die "下载的二进制返回了异常版本号，拒绝继续: $_gotv" ;;
    esac
    TARGET_VERSION=$_gotv
    log "根据二进制自报版本确定目标版本: $TARGET_VERSION"
  fi
}

plan_release() {
  PLANNED_TARGET=""
  BINARY_ACTION="none"

  if [ -n "$TARGET_VERSION" ]; then
    PLANNED_TARGET=$TARGET_VERSION
  elif [ "$CUSTOM_BASE" = 1 ] && [ "$BASE_HAS_PLACEHOLDER" = 0 ]; then
    PLANNED_TARGET=""
  else
    resolve_latest_version
    PLANNED_TARGET=$LATEST_TAG
    log "最新版本: $PLANNED_TARGET"
  fi

  # 已装目标版本且 env 已存在：不访问网络，不替换二进制；后续仍会补齐目录/单元并检查服务。
  if [ -n "$PLANNED_TARGET" ] && [ "$EXISTING_BIN" = 1 ] &&
    [ -n "$EXISTING_VERSION" ] && [ "$EXISTING_VERSION" = "$PLANNED_TARGET" ] &&
    [ "$ENV_EXISTS" = 1 ]; then
    TARGET_VERSION=$PLANNED_TARGET
    BINARY_ACTION="none"
    log "已安装目标版本 $TARGET_VERSION，跳过下载与二进制替换"
    return 0
  fi

  if [ "$CUSTOM_BASE" = 1 ]; then
    if [ -n "$PLANNED_TARGET" ]; then
      ASSET_BASE=$(asset_base_for_version "$PLANNED_TARGET")
    else
      ASSET_BASE=$BASE_URL
    fi
  else
    ASSET_BASE=$(asset_base_for_version "$PLANNED_TARGET")
  fi
  while [ "${ASSET_BASE%/}" != "$ASSET_BASE" ]; do ASSET_BASE=${ASSET_BASE%/}; done
  [ -n "$ASSET_BASE" ] || die "解析得到的 release 资产地址为空"

  if [ ! -d "$OPT_DIR" ]; then
    if [ -e "$OPT_DIR" ]; then die "$OPT_DIR 存在但不是目录"; fi
    mkdir -p "$OPT_DIR" || die "无法创建目录: $OPT_DIR"
    OPT_DIR_CREATED=1
  fi
  STAGE_BIN=$(mktemp "$OPT_DIR/.rollcall-server.XXXXXX") || die "无法在 $OPT_DIR 创建暂存文件"
  chmod 0600 "$STAGE_BIN" || die "无法设置暂存文件权限: $STAGE_BIN"

  fetch_and_verify_release

  if [ "$EXISTING_BIN" = 1 ]; then
    EXISTING_SHA=$(hash_file "$BIN" 2>/dev/null | tr 'A-F' 'a-f') || EXISTING_SHA=""
    if [ "$EXISTING_VERSION" = "$TARGET_VERSION" ] && [ -x "$BIN" ] &&
      [ "$EXISTING_SHA" = "$EXPECTED_SHA" ]; then
      BINARY_ACTION="none"
      log "已安装相同版本且校验和一致，无需替换二进制"
    else
      BINARY_ACTION="upgrade"
    fi
  else
    BINARY_ACTION="install"
  fi
}

# ---------------------------------------------------------------------------
# 文件系统操作
# ---------------------------------------------------------------------------

nologin_path() {
  for _p in /usr/sbin/nologin /sbin/nologin /usr/bin/nologin /bin/false /usr/bin/false; do
    if [ -x "$_p" ]; then
      printf '%s' "$_p"
      return 0
    fi
  done
  printf '%s' /sbin/nologin
}

group_exists() {
  if command -v getent >/dev/null 2>&1; then
    if getent group "$1" >/dev/null 2>&1; then return 0; fi
    return 1
  fi
  grep -q "^$1:" /etc/group 2>/dev/null
}

ensure_user_group() {
  if ! id -u "$SERVICE_USER" >/dev/null 2>&1; then
    if ! group_exists "$SERVICE_GROUP"; then
      command -v groupadd >/dev/null 2>&1 || die "用户组 $SERVICE_GROUP 不存在，且缺少 groupadd"
      groupadd --system "$SERVICE_GROUP" || die "创建用户组 $SERVICE_GROUP 失败"
    fi
    _nologin=$(nologin_path)
    if command -v useradd >/dev/null 2>&1; then
      useradd --system --gid "$SERVICE_GROUP" --home-dir "$SERVICE_HOME" \
        --no-create-home --shell "$_nologin" "$SERVICE_USER" ||
        die "创建系统用户 $SERVICE_USER 失败"
    elif command -v adduser >/dev/null 2>&1; then
      adduser --system --ingroup "$SERVICE_GROUP" --home "$SERVICE_HOME" \
        --no-create-home --shell "$_nologin" "$SERVICE_USER" ||
        die "创建系统用户 $SERVICE_USER 失败"
    else
      die "缺少 useradd/adduser，无法创建系统用户 $SERVICE_USER"
    fi
    id -u "$SERVICE_USER" >/dev/null 2>&1 || die "创建系统用户 $SERVICE_USER 后校验失败"
    log "已创建系统用户 $SERVICE_USER（无登录 shell: $_nologin；home=$SERVICE_HOME 不创建）"
  else
    if ! group_exists "$SERVICE_GROUP"; then
      command -v groupadd >/dev/null 2>&1 || die "用户组 $SERVICE_GROUP 不存在，且缺少 groupadd"
      groupadd --system "$SERVICE_GROUP" || die "创建用户组 $SERVICE_GROUP 失败"
      log "已创建用户组 $SERVICE_GROUP（服务将以 Group=$SERVICE_GROUP 运行）"
    fi
    log "系统用户 $SERVICE_USER 已存在，保持不动"
  fi
}

ensure_directories() {
  if [ -e "$OPT_DIR" ] && [ ! -d "$OPT_DIR" ]; then die "$OPT_DIR 存在但不是目录"; fi
  if [ ! -d "$OPT_DIR" ]; then
    mkdir -p "$OPT_DIR" || die "无法创建目录: $OPT_DIR"
    OPT_DIR_CREATED=1
  fi
  chown root:root "$OPT_DIR" || die "设置 $OPT_DIR 属主失败"
  chmod 0755 "$OPT_DIR" || die "设置 $OPT_DIR 权限失败"

  if [ -e "$ENV_DIR" ] && [ ! -d "$ENV_DIR" ]; then die "$ENV_DIR 存在但不是目录"; fi
  if [ ! -d "$ENV_DIR" ]; then
    mkdir -p "$ENV_DIR" || die "无法创建目录: $ENV_DIR"
    chmod 0755 "$ENV_DIR" || die "设置 $ENV_DIR 权限失败"
    chown root:root "$ENV_DIR" || die "设置 $ENV_DIR 属主失败"
  fi

  if [ ! -d "$UNIT_DIR" ]; then
    mkdir -p "$UNIT_DIR" || die "无法创建目录: $UNIT_DIR"
    chmod 0755 "$UNIT_DIR" || die "设置 $UNIT_DIR 权限失败"
    chown root:root "$UNIT_DIR" || die "设置 $UNIT_DIR 属主失败"
  fi

  if [ -e "$DATA_DIR" ] && [ ! -d "$DATA_DIR" ]; then die "$DATA_DIR 存在但不是目录"; fi
  if [ ! -d "$DATA_DIR" ]; then
    mkdir -p "$DATA_DIR" || die "无法创建数据目录: $DATA_DIR"
  fi
  chown "$SERVICE_USER:$SERVICE_GROUP" "$DATA_DIR" || die "设置数据目录属主失败: $DATA_DIR"
  chmod 0700 "$DATA_DIR" || die "设置数据目录权限失败: $DATA_DIR"
}

render_env() {
  _dest=$1
  {
    printf '%s\n' "# Rollcall 服务端配置（由 rollcall-install.sh 首次安装生成；权限 0600）"
    printf '%s\n' "# 修改后执行: systemctl restart rollcall-server"
    printf '%s\n' "# 完整变量说明见仓库 deploy/rollcall.env.example。初始密码仅在首次建号时生效。"
    printf '\n'
    env_line ROLLCALL_ADDR "$ADDR_VALUE"
    env_line ROLLCALL_DATA "$DEFAULT_DATA_DIR"
    env_line ROLLCALL_ADMIN_USER "$ADMIN_USER_VALUE"
    if [ -n "$ADMIN_EMAIL_VALUE" ]; then env_line ROLLCALL_ADMIN_EMAIL "$ADMIN_EMAIL_VALUE"; fi
    env_line ROLLCALL_ADMIN_PASSWORD "$ADMIN_PASSWORD_VALUE"
    printf '\n'
    printf '%s\n' "# 以下设置仅在安装时通过环境变量显式指定时写入；其他 ROLLCALL_* 可在此手工添加。"
    if [ -n "$TRUSTED_PROXIES_VALUE" ]; then env_line ROLLCALL_TRUSTED_PROXIES "$TRUSTED_PROXIES_VALUE"; fi
    if [ -n "$PANEL_LINK_VALUE" ]; then env_line ROLLCALL_PANEL_LINK "$PANEL_LINK_VALUE"; fi
    if [ -n "$TIMEZONE_VALUE" ]; then env_line ROLLCALL_TIMEZONE "$TIMEZONE_VALUE"; fi
    if [ -n "$AGENT_DIR_VALUE" ]; then env_line ROLLCALL_AGENT_DIR "$AGENT_DIR_VALUE"; fi
    if [ -n "$ALLOW_INSECURE_VALUE" ]; then env_line ROLLCALL_ALLOW_INSECURE "$ALLOW_INSECURE_VALUE"; fi
    if [ -n "$ALLOW_PRIVATE_PROBES_VALUE" ]; then env_line ROLLCALL_ALLOW_PRIVATE_PROBES "$ALLOW_PRIVATE_PROBES_VALUE"; fi
    if [ -n "$ALLOW_PRIVATE_NOTIFY_VALUE" ]; then env_line ROLLCALL_ALLOW_PRIVATE_NOTIFY "$ALLOW_PRIVATE_NOTIFY_VALUE"; fi
    if [ -n "$ALLOW_PRIVATE_OFFSITE_VALUE" ]; then env_line ROLLCALL_ALLOW_PRIVATE_OFFSITE "$ALLOW_PRIVATE_OFFSITE_VALUE"; fi
    if [ -n "$INSECURE_PROBE_TLS_VALUE" ]; then env_line ROLLCALL_INSECURE_PROBE_TLS "$INSECURE_PROBE_TLS_VALUE"; fi
    if [ -n "$UPDATE_CHECK_VALUE" ]; then env_line ROLLCALL_UPDATE_CHECK "$UPDATE_CHECK_VALUE"; fi
    if [ -n "$TLS_CERT_VALUE" ]; then env_line ROLLCALL_TLS_CERT "$TLS_CERT_VALUE"; fi
    if [ -n "$TLS_KEY_VALUE" ]; then env_line ROLLCALL_TLS_KEY "$TLS_KEY_VALUE"; fi
    printf '\n'
    printf '%s\n' "# HTTPS（任选其一）："
    printf '%s\n' "#  A. 反向代理（推荐）：推荐 ROLLCALL_ADDR=127.0.0.1:19080；在面板设置对外地址，并设置"
    printf '%s\n' "#     ROLLCALL_PANEL_LINK=https://status.example.com 与 ROLLCALL_TRUSTED_PROXIES=<代理网段>"
    printf '%s\n' "#  B. 内置 TLS：取消下面两行注释并填入服务用户可读的证书/私钥路径"
    printf '%s\n' "# ROLLCALL_TLS_CERT=/etc/rollcall/tls/fullchain.pem"
    printf '%s\n' "# ROLLCALL_TLS_KEY=/etc/rollcall/tls/privkey.pem"
    printf '%s\n' "# 若确需明文监听非回环地址（不推荐）：ROLLCALL_ADDR=0.0.0.0:19080 且 ROLLCALL_ALLOW_INSECURE=1"
    printf '%s\n' "# 登录后在「设置 → 管理员账号」修改密码；之后可从本文件清空 ROLLCALL_ADMIN_PASSWORD。"
  } >"$_dest"
}

apply_env() {
  ENV_CREATED=0
  ENV_CHANGED=0
  if [ "$ENV_EXISTS" = 0 ]; then
    render_env "$TMP_DIR/rollcall.env" || die "生成 env 内容失败"
    TMP_ENV=$(mktemp "$ENV_DIR/.rollcall.env.XXXXXX") || die "无法在 $ENV_DIR 创建 env 临时文件"
    cat "$TMP_DIR/rollcall.env" >"$TMP_ENV" || die "写入 env 临时文件失败"
    chown root:root "$TMP_ENV" || die "设置 env 属主失败"
    chmod 0600 "$TMP_ENV" || die "设置 env 权限失败"
    sync
    mv -f "$TMP_ENV" "$ENV_FILE" || die "安装 env 文件失败: $ENV_FILE"
    TMP_ENV=""
    ENV_CREATED=1
    log "已生成配置 $ENV_FILE_LOGICAL（0600）"
    return 0
  fi

  # 已存在：不覆盖任何内容，只收紧权限；缺 ROLLCALL_DATA 时追加所需的默认值。
  chown root:root "$ENV_FILE" || die "设置 env 属主失败: $ENV_FILE"
  chmod 0600 "$ENV_FILE" || die "设置 env 权限失败: $ENV_FILE"
  if [ "$ENV_NEEDS_DATA_LINE" = 1 ]; then
    TMP_ENV=$(mktemp "$ENV_DIR/.rollcall.env.XXXXXX") || die "无法在 $ENV_DIR 创建 env 临时文件"
    cp -p "$ENV_FILE" "$TMP_ENV" || die "复制已有 env 失败"
    {
      printf '\n# 由 rollcall-install.sh 补充：服务端数据目录\n'
      printf 'ROLLCALL_DATA=%s\n' "$DEFAULT_DATA_DIR"
    } >>"$TMP_ENV" || die "追加 ROLLCALL_DATA 失败"
    chown root:root "$TMP_ENV" || die "设置 env 属主失败"
    chmod 0600 "$TMP_ENV" || die "设置 env 权限失败"
    sync
    mv -f "$TMP_ENV" "$ENV_FILE" || die "更新 env 文件失败: $ENV_FILE"
    TMP_ENV=""
    ENV_CHANGED=1
    log "已有 env 未设置 ROLLCALL_DATA，已追加 ROLLCALL_DATA=$DEFAULT_DATA_DIR（其余内容未改动）"
  else
    log "已存在 $ENV_FILE_LOGICAL，保留现有配置（不覆盖、不打印已有密码；权限已确保 0600）"
  fi
}

render_unit() {
  cat <<EOF
# Managed by rollcall-install.sh. Local changes belong in a systemd drop-in.
[Unit]
Description=Rollcall Server (fleet monitoring)
Documentation=https://github.com/motao123/rollcall
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=rollcall
Group=rollcall
WorkingDirectory=/opt/rollcall
EnvironmentFile=/etc/rollcall/rollcall.env
ExecStart=/opt/rollcall/rollcall-server
Restart=always
RestartSec=5s

NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=$DATA_DIR_LOGICAL
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true
LockPersonality=true
MemoryDenyWriteExecute=true
RestrictNamespaces=true

[Install]
WantedBy=multi-user.target
EOF
}

apply_unit() {
  UNIT_CHANGED=0
  render_unit >"$TMP_DIR/rollcall-server.service" || die "生成 systemd 单元内容失败"
  if [ -e "$UNIT_FILE" ]; then
    if cmp -s "$TMP_DIR/rollcall-server.service" "$UNIT_FILE"; then
      log "systemd 单元无变化: $UNIT_LOGICAL"
      return 0
    fi
    cp -p "$UNIT_FILE" "$UNIT_BACKUP" || die "备份旧 systemd 单元失败: $UNIT_BACKUP"
    chmod 0644 "$UNIT_BACKUP" 2>/dev/null || true
    log "已备份旧 systemd 单元到 $UNIT_BACKUP（原文件可能包含自定义配置；如需保留请改用 drop-in）"
  fi
  TMP_UNIT=$(mktemp "$UNIT_DIR/.rollcall-server.service.XXXXXX") || die "无法在 $UNIT_DIR 创建单元临时文件"
  cat "$TMP_DIR/rollcall-server.service" >"$TMP_UNIT" || die "写入单元临时文件失败"
  chown root:root "$TMP_UNIT" || die "设置 systemd 单元属主失败"
  chmod 0644 "$TMP_UNIT" || die "设置 systemd 单元权限失败"
  sync
  mv -f "$TMP_UNIT" "$UNIT_FILE" || die "安装 systemd 单元失败: $UNIT_FILE"
  TMP_UNIT=""
  UNIT_CHANGED=1
  log "已安装 systemd 单元: $UNIT_LOGICAL"
}

apply_binary() {
  BINARY_REPLACED=0
  HAVE_PREV=0
  case "$BINARY_ACTION" in
    none)
      if [ "$EXISTING_BIN" = 1 ]; then log "二进制保持当前版本 $TARGET_VERSION，未替换"; fi
      ;;
    install|upgrade)
      if [ -z "$STAGE_BIN" ] || [ ! -f "$STAGE_BIN" ]; then
        die "内部错误：缺少已校验的暂存二进制，未替换现有版本"
      fi
      chown root:root "$STAGE_BIN" || die "设置新二进制属主失败"
      chmod 0755 "$STAGE_BIN" || die "设置新二进制执行权限失败"
      sync

      if [ -f "$BIN" ]; then
        PREV_TMP=$(mktemp "$OPT_DIR/.rollcall-server.prev.XXXXXX") || die "无法创建旧版本备份临时文件"
        cp -p "$BIN" "$PREV_TMP" || die "备份当前二进制失败（未替换）"
        chown root:root "$PREV_TMP" || die "设置备份属主失败（未替换）"
        chmod 0755 "$PREV_TMP" || die "设置备份权限失败（未替换）"
        sync
        mv -f "$PREV_TMP" "$BIN_PREV" || die "保存旧版本备份失败（未替换）"
        PREV_TMP=""
        HAVE_PREV=1
        log "已备份旧版本到 $BIN_PREV"
      fi

      sync
      mv -f "$STAGE_BIN" "$BIN" || die "替换二进制失败: $BIN"
      STAGE_BIN=""
      sync
      BINARY_REPLACED=1
      if [ "$EXISTING_BIN" = 1 ] && [ -n "$EXISTING_VERSION" ] && [ "$EXISTING_VERSION" != "$TARGET_VERSION" ]; then
        log "已安装二进制: $EXISTING_VERSION -> $TARGET_VERSION"
      else
        log "已安装二进制: $TARGET_VERSION"
      fi
      ;;
    *)
      die "内部错误：未知二进制操作 $BINARY_ACTION"
      ;;
  esac
}

# ---------------------------------------------------------------------------
# 健康检查 / 回滚 / 启动
# ---------------------------------------------------------------------------

resolve_health_target() {
  _h_addr=$(env_file_value "$ENV_FILE" ROLLCALL_ADDR)
  if [ -z "$_h_addr" ]; then _h_addr=$DEFAULT_ADDR; fi
  validate_addr_value ROLLCALL_ADDR "$_h_addr"
  _h_cert=$(env_file_value "$ENV_FILE" ROLLCALL_TLS_CERT)
  _h_key=$(env_file_value "$ENV_FILE" ROLLCALL_TLS_KEY)
  _h_scheme=http
  HEALTH_INSECURE_TLS=0
  if [ -n "$_h_cert" ] && [ -n "$_h_key" ]; then
    _h_scheme=https
    HEALTH_INSECURE_TLS=1
  fi
  EFFECTIVE_TLS=$HEALTH_INSECURE_TLS

  _h_port=${_h_addr##*:}
  _h_host=${_h_addr%:*}
  case "$_h_host" in
    ''|'0.0.0.0'|'*') _h_host=127.0.0.1 ;;
    '::'|'[::]'|'[::0]') _h_host='[::1]' ;;
    \[*\]) ;;
    *:*) _h_host="[$_h_host]" ;;
  esac
  HEALTH_URL="$_h_scheme://$_h_host:$_h_port/readyz"
  EFFECTIVE_ADDR=$_h_addr
  EFFECTIVE_TLS_CERT=$_h_cert
  EFFECTIVE_TLS_KEY=$_h_key
  PANEL_LINK_EFFECTIVE=$(env_file_value "$ENV_FILE" ROLLCALL_PANEL_LINK || true)
  ADMIN_USER_EFFECTIVE=$(env_file_value "$ENV_FILE" ROLLCALL_ADMIN_USER || true)
  if [ -z "$ADMIN_USER_EFFECTIVE" ]; then ADMIN_USER_EFFECTIVE="admin"; fi
}

health_once() {
  _want=$1
  systemctl is-active --quiet "$SERVICE" 2>/dev/null || return 1
  if [ "$HEALTH_INSECURE_TLS" = 1 ]; then
    _body=$(curl -kfsS --max-time 3 "$HEALTH_URL" 2>/dev/null) || return 1
  else
    _body=$(curl -fsS --max-time 3 "$HEALTH_URL" 2>/dev/null) || return 1
  fi
  [ -n "$_body" ] || return 1
  _reported=$(printf '%s' "$_body" |
    sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
  if [ -n "$_want" ] && [ "$_reported" != "$_want" ]; then
    return 1
  fi
  return 0
}

wait_healthy() {
  _want=$1
  _i=0
  while [ "$_i" -lt "$HEALTH_TIMEOUT" ]; do
    if health_once "$_want"; then return 0; fi
    _i=$((_i + 1))
    if [ "$_i" -lt "$HEALTH_TIMEOUT" ]; then sleep 1; fi
  done
  return 1
}

print_failure_context() {
  log "排查命令: journalctl -u $SERVICE -n 100 --no-pager"
  if command -v systemctl >/dev/null 2>&1; then
    systemctl status "$SERVICE" --no-pager -n 20 >&2 || true
  fi
  if command -v journalctl >/dev/null 2>&1; then
    warn "最近服务日志（journalctl -u $SERVICE）:"
    journalctl -u "$SERVICE" -n 30 --no-pager >&2 || true
  fi
}

restore_prev_binary() {
  [ -f "$BIN_PREV" ] || return 1
  RESTORE_TMP=$(mktemp "$OPT_DIR/.rollcall-server.restore.XXXXXX") || return 1
  if ! cp -p "$BIN_PREV" "$RESTORE_TMP"; then
    rm -f "$RESTORE_TMP" || true
    RESTORE_TMP=""
    return 1
  fi
  chown root:root "$RESTORE_TMP" 2>/dev/null || true
  chmod 0755 "$RESTORE_TMP" 2>/dev/null || true
  sync
  if ! mv -f "$RESTORE_TMP" "$BIN"; then
    rm -f "$RESTORE_TMP" || true
    RESTORE_TMP=""
    return 1
  fi
  RESTORE_TMP=""
  sync
  return 0
}

handle_failure() {
  _reason=$1
  warn "$_reason"
  print_failure_context

  if [ "$HAVE_PREV" = 1 ] && [ -f "$BIN_PREV" ]; then
    log "尝试回滚二进制到旧版本（$BIN_PREV）..."
    _oldver=$(binary_version "$BIN_PREV" || true)
    if restore_prev_binary; then
      if [ "$SERVICE_WAS_ACTIVE" = 1 ]; then
        if systemctl restart "$SERVICE"; then
          if wait_healthy "$_oldver"; then
            warn "新版本未就绪，已自动回滚到旧版本 ${_oldver:-未知} 并恢复服务；请检查日志后重试其他版本或修复问题。"
          else
            warn "已恢复旧版本二进制，但服务重启后健康检查仍未通过；请人工检查（journalctl -u $SERVICE）。"
          fi
        else
          warn "已恢复旧版本二进制，但 systemctl restart 失败；请人工检查（journalctl -u $SERVICE）。"
        fi
      else
        systemctl stop "$SERVICE" >/dev/null 2>&1 || true
        if [ "$SERVICE_WAS_ENABLED" = 0 ]; then
          systemctl disable "$SERVICE" >/dev/null 2>&1 || true
        fi
        warn "已恢复旧版本二进制 ${_oldver:-未知}；服务在本次操作前未运行，已停止并恢复原来的启用状态。"
      fi
    else
      warn "自动回滚旧二进制失败；请手动从 $BIN_PREV 恢复并重启服务。"
    fi
  elif [ "$SERVICE_WAS_ACTIVE" = 0 ]; then
    # 首次安装，或原本未运行且本次没有旧二进制可回滚：停止并禁用，避免 crash-loop/开机自启。
    systemctl stop "$SERVICE" >/dev/null 2>&1 || true
    if [ "$SERVICE_WAS_ENABLED" = 0 ]; then
      systemctl disable "$SERVICE" >/dev/null 2>&1 || true
      warn "服务未通过健康检查；已停止并禁用 $SERVICE（安装文件保留用于排查）"
    else
      warn "服务未通过健康检查；已停止 $SERVICE（此前已启用，保留启用状态；安装文件保留用于排查）"
    fi
    log "修复后重跑本脚本即可；需要彻底清理时人工核对后删除 $UNIT_LOGICAL、$BIN_LOGICAL、$ENV_FILE_LOGICAL（数据目录 $DATA_DIR_LOGICAL 请先确认有备份）"
  else
    warn "服务运行失败，但本次未替换二进制，无法自动回滚；请检查配置与日志"
    if [ "$UNIT_CHANGED" = 1 ] && [ -f "$UNIT_BACKUP" ]; then
      log "旧 systemd 单元备份在 $UNIT_BACKUP；如需恢复: cp $UNIT_BACKUP $UNIT_LOGICAL && systemctl daemon-reload && systemctl restart $SERVICE"
    fi
    log "排查命令: journalctl -u $SERVICE -n 100 --no-pager"
  fi
  exit 1
}

print_summary() {
  _access=${HEALTH_URL%/readyz}
  _data_owner="$SERVICE_USER:$SERVICE_GROUP"
  printf '\n'
  log "================================================================"
  if [ "$NOOP" = 1 ]; then
    log "Rollcall $TARGET_VERSION 已安装且服务健康，无需改动"
  else
    log "Rollcall $TARGET_VERSION 安装/更新完成"
  fi
  log "================================================================"
  log "版本: $TARGET_VERSION"
  log "二进制: $BIN_LOGICAL（root:root 0755）"
  log "数据目录: $DATA_DIR_LOGICAL（0700，属主 $_data_owner）"
  log "配置文件: $ENV_FILE_LOGICAL（0600）"
  log "systemd 单元: $UNIT_LOGICAL（EnvironmentFile=/etc/rollcall/rollcall.env）"
  log "健康检查: $HEALTH_URL"
  if [ "$EFFECTIVE_TLS" = 1 ]; then
    log "内置 TLS: 已启用（ROLLCALL_TLS_CERT=$EFFECTIVE_TLS_CERT，ROLLCALL_TLS_KEY=$EFFECTIVE_TLS_KEY）"
  fi
  if [ -f "$BIN_PREV" ]; then
    log "旧版本备份: $BIN_LOGICAL.prev（可用 deploy/rollcall-server-upgrade.sh rollback 或手动替换后 restart 回滚）"
  fi
  printf '\n'
  log "访问地址: $_access"
  case "$EFFECTIVE_ADDR" in
    '127.0.0.1:'*|'localhost:'*|'[::1]:'*)
      log "  当前仅监听回环（ROLLCALL_ADDR=$EFFECTIVE_ADDR）；远程访问请先配置 HTTPS 反代，或用 SSH 隧道：ssh -L 19080:127.0.0.1:19080 <服务器>"
      ;;
    '0.0.0.0:'*|':'*|'[::]:'*|'[::0]:'*)
      log "  当前监听所有网卡（ROLLCALL_ADDR=$EFFECTIVE_ADDR）；对外请使用 http(s)://<服务器IP或域名>:${EFFECTIVE_ADDR##*:} 并配置 HTTPS"
      ;;
    *)
      log "  当前监听 $EFFECTIVE_ADDR；请确认防火墙与 HTTPS 配置"
      ;;
  esac
  if [ -n "$PANEL_LINK_EFFECTIVE" ]; then
    log "  对外地址（ROLLCALL_PANEL_LINK）: $PANEL_LINK_EFFECTIVE"
  fi
  printf '\n'
  if [ "$ENV_CREATED" = 1 ]; then
    log "初始管理员: $ADMIN_USER_VALUE"
    if [ "$ADMIN_PASSWORD_SOURCE" = generated ]; then
      log "初始密码: $ADMIN_PASSWORD_VALUE  （仅本次显示一次；已写入 env 0600，请立即登录并在「设置 → 管理员账号」修改）"
    else
      log "初始密码: <由 ROLLCALL_ADMIN_PASSWORD 提供，已写入 env，不在输出中显示>"
    fi
    log "  用户名/密码位置: $ENV_FILE_LOGICAL（ROLLCALL_ADMIN_USER / ROLLCALL_ADMIN_PASSWORD）"
    if [ "$ADMIN_ALREADY_EXISTS" = 1 ]; then
      warn "数据目录已存在管理员账号（admin-user.json），env 中的初始密码不会覆盖它；忘记密码请按 docs/manual.md「重置管理员密码」处理"
    fi
  else
    log "管理员用户（env 配置值）: $ADMIN_USER_EFFECTIVE"
    log "  已有配置：不覆盖、不重复显示密码；密码位置 $ENV_FILE_LOGICAL 的 ROLLCALL_ADMIN_PASSWORD（0600）"
    if [ -f "$DATA_DIR/initial-admin-password.txt" ]; then
      log "  检测到服务端生成的初始密码文件: $DATA_DIR_LOGICAL/initial-admin-password.txt（0600，首次登录后自动删除）"
    fi
    log "  若已修改过密码或 env 中密码已清空，请使用你设置的密码；忘记密码见 docs/manual.md「重置管理员密码」"
  fi
  printf '\n'
  log "下一步（接入节点）:"
  log "  1. 打开面板「概览」→「＋ 接入节点」→ 新建节点，复制页面生成的接入命令到目标 Linux 执行。"
  log "     命令形如: curl -fsSL '${PANEL_LINK_EFFECTIVE:-<对外地址>}/agent/install.sh' | sudo sh -s -- '${PANEL_LINK_EFFECTIVE:-<对外地址>}' '<node-id>' '<token>'"
  log "     注意: /agent/install.sh 需要服务端启用 Agent 分发目录：在 $ENV_FILE_LOGICAL 设置"
  log "           ROLLCALL_AGENT_DIR=/opt/rollcall/agent，并放入同版本的 rollcall-agent-linux-{amd64,arm64,arm,386} 后重启。"
  log "           未启用时面板仍可建节点，请按 docs/manual.md「5.1 一条命令接入」手动安装 Agent。"
  printf '\n'
  log "HTTPS 配置（任选其一；修改 $ENV_FILE_LOGICAL 后执行 systemctl restart rollcall-server）:"
  log "  A. 反向代理（推荐）: 推荐将 ROLLCALL_ADDR 设为 127.0.0.1:19080；Caddy 示例:"
  log "       status.example.com { reverse_proxy 127.0.0.1:19080 }"
  log "     设置 ROLLCALL_PANEL_LINK=https://status.example.com；反代不在回环时设置 ROLLCALL_TRUSTED_PROXIES=<代理CIDR>。"
  log "     nginx 需关闭 proxy_buffering（SSE 必需），样例见 deploy/nginx.conf 与 docs/manual.md。"
  log "  B. 内置 TLS: 把证书/私钥放到服务用户可读的位置，并在 env 设置:"
  log "       ROLLCALL_TLS_CERT=/etc/rollcall/tls/fullchain.pem"
  log "       ROLLCALL_TLS_KEY=/etc/rollcall/tls/privkey.pem"
  log "     如需直接监听公网，再改 ROLLCALL_ADDR=0.0.0.0:19080（启用 TLS 后无需 ROLLCALL_ALLOW_INSECURE）。"
  log "常用运维: systemctl status $SERVICE --no-pager | journalctl -u $SERVICE -n 100 --no-pager"
  printf '\n'
}

apply_and_start() {
  if [ "$EXISTING_BIN" = 1 ]; then
    log "安装/更新 Rollcall 服务端: ${EXISTING_VERSION:-未知/不可执行} -> $TARGET_VERSION"
  else
    log "首次安装 Rollcall 服务端: $TARGET_VERSION（架构 $ARCH）"
  fi

  ensure_user_group
  ensure_directories
  apply_env
  apply_unit
  apply_binary
  resolve_health_target

  NEED_START=0
  if [ "$BINARY_REPLACED" = 1 ] || [ "$ENV_CREATED" = 1 ] || [ "$ENV_CHANGED" = 1 ] ||
    [ "$UNIT_CHANGED" = 1 ] || [ "$SERVICE_WAS_ACTIVE" = 0 ]; then
    NEED_START=1
  fi
  if [ "$NEED_START" = 0 ]; then
    if health_once "$TARGET_VERSION"; then
      NOOP=1
      INSTALL_DONE=1
      log "已安装目标版本 $TARGET_VERSION，配置与 systemd 单元无变化且服务健康，跳过重启"
      print_summary
      return 0
    fi
    NEED_START=1
  fi

  if [ "$UNIT_CHANGED" = 1 ]; then
    log "重新加载 systemd 配置（daemon-reload）"
    if ! systemctl daemon-reload; then
      handle_failure "systemctl daemon-reload 失败（systemd 单元可能有误）"
    fi
  fi

  SVC_OK=1
  if [ "$SERVICE_WAS_ACTIVE" = 1 ]; then
    log "启用并重启服务: $SERVICE"
    systemctl enable "$SERVICE" || SVC_OK=0
    if [ "$SVC_OK" = 1 ]; then
      systemctl restart "$SERVICE" || SVC_OK=0
    fi
  else
    log "启用并启动服务: systemctl enable --now $SERVICE"
    systemctl enable --now "$SERVICE" || SVC_OK=0
  fi

  if [ "$SVC_OK" != 1 ]; then
    handle_failure "systemctl 启用/启动服务失败"
  fi

  log "等待服务就绪: $HEALTH_URL（期望版本 $TARGET_VERSION，超时 ${HEALTH_TIMEOUT}s）"
  if ! wait_healthy "$TARGET_VERSION"; then
    handle_failure "健康检查失败: $HEALTH_URL 在 ${HEALTH_TIMEOUT}s 内未返回 HTTP 200 且版本为 $TARGET_VERSION"
  fi

  INSTALL_DONE=1
  log "服务已就绪: $HEALTH_URL（$TARGET_VERSION）"
  print_summary
}

main() {
  parse_args "$@"
  need_root
  setup_paths
  if [ "$TEST_MODE" = 1 ]; then
    log "测试模式: ROLLCALL_INSTALL_TEST_ROOT=$ROOT（仅用于自动化测试；系统路径已重定位，跳过 ELF 魔数检查）"
  fi
  detect_platform
  check_systemd
  check_requirements
  collect_env_inputs
  validate_common_inputs
  init_temp_and_lock
  inspect_existing
  plan_environment
  plan_release
  apply_and_start
}

main "$@"
