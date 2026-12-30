#!/bin/sh
# Rollcall 服务端安装脚本（deploy/rollcall-install.sh）的可重复集成测试。
#
# 不需要 root、systemd 或网络：PATH 中注入 id/uname/useradd/groupadd/chown/
# systemctl/journalctl/curl/chmod 等 stub，系统路径由 ROLLCALL_INSTALL_TEST_ROOT
# 重定位到临时目录；release 资产用 shell 脚本伪二进制 + 真实 sha256sum 生成。
# 另有一个测试用真实 curl 以 file:// 下载（不可用时自动跳过）。
#
# 用法:
#   sh tools/install-test.sh
#   sh tools/install-test.sh fresh              # 只跑名称包含 fresh 的用例
#   TEST_SH=dash sh tools/install-test.sh       # 用 dash 执行被测脚本
#
# 不覆盖：真实 systemd 启动、真实 useradd/NSS、真实 root 权限位（Windows/MSYS 上
# chmod 不回显，权限断言自动跳过，但仍会断言 chmod 调用）；这些需在 Linux 主机复核。
# shellcheck disable=SC2016,SC2030,SC2031,SC2089,SC2090
set -eu

DIR=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
INSTALL="$DIR/deploy/rollcall-install.sh"
TEST_SELF="$DIR/tools/install-test.sh"
SH=${TEST_SH:-sh}
FILTER=${1:-}

REAL_CURL=$(command -v curl 2>/dev/null || true)
REAL_CHMOD=$(command -v chmod 2>/dev/null || true)
ORIG_PATH=$PATH
WORK=$(mktemp -d "${TMPDIR:-/tmp}/rollcall-install-test.XXXXXX")
STUB_BIN="$WORK/bin"
mkdir -p "$STUB_BIN"

# 清掉外部可能残留的安装器环境变量，测试内部显式 export。
unset ROLLCALL_VERSION ROLLCALL_RELEASE_BASE_URL ROLLCALL_ADDR ROLLCALL_ALLOW_INSECURE \
  ROLLCALL_ADMIN_USER ROLLCALL_ADMIN_EMAIL ROLLCALL_ADMIN_PASSWORD \
  ROLLCALL_TRUSTED_PROXIES ROLLCALL_PANEL_LINK ROLLCALL_TIMEZONE \
  ROLLCALL_TLS_CERT ROLLCALL_TLS_KEY ROLLCALL_AGENT_DIR \
  ROLLCALL_ALLOW_PRIVATE_PROBES ROLLCALL_ALLOW_PRIVATE_NOTIFY \
  ROLLCALL_ALLOW_PRIVATE_OFFSITE ROLLCALL_INSECURE_PROBE_TLS ROLLCALL_UPDATE_CHECK \
  ROLLCALL_HEALTH_TIMEOUT ROLLCALL_DOWNLOAD_TIMEOUT ROLLCALL_INSTALL_TEST_ROOT \
  STUB_API_TAG STUB_API_FAIL STUB_REDIRECT_URL STUB_USE_REAL_CURL \
  STUB_SYSTEMD_BROKEN FAKE_UID FAKE_UNAME_S FAKE_UNAME_M TEST_PATH_PREFIX 2>/dev/null || true

cleanup() {
  rm -rf "$WORK" || true
}
trap cleanup EXIT INT TERM HUP

# ---------------------------------------------------------------------------
# 测试辅助
# ---------------------------------------------------------------------------

PASS=0
FAIL=0
TEST_NO=0

fail() {
  printf '  FAIL: %s\n' "$*" >&2
  exit 1
}

expect_eq() {
  [ "$1" = "$2" ] || fail "${3:-expected '$2', got '$1'}"
}

expect_contains() {
  case "$1" in
    *"$2"*) ;;
    *) fail "${3:-missing '$2' in output}" ;;
  esac
}

expect_not_contains() {
  case "$1" in
    *"$2"*) fail "${3:-unexpected '$2' in output}" ;;
  esac
}

expect_file() { [ -f "$1" ] || fail "missing file: $1"; }
expect_dir() { [ -d "$1" ] || fail "missing dir: $1"; }
expect_absent() { [ ! -e "$1" ] || fail "unexpected path: $1"; }
expect_contains_file() { grep -Fq -- "$2" "$1" || fail "missing '$2' in $1"; }
expect_not_contains_file() { if grep -Fq -- "$2" "$1"; then fail "unexpected '$2' in $1"; fi; }
expect_line() { grep -Fqx -- "$2" "$1" || fail "missing line '$2' in $1"; }
expect_stub_contains() { expect_contains_file "$STUB_LOG" "$1"; }
expect_stub_not_contains() { expect_not_contains_file "$STUB_LOG" "$1"; }

expect_ok() {
  # $1=rc $2=log file
  [ "$1" -eq 0 ] || {
    printf '  install exited %s; log follows:\n' "$1" >&2
    cat "$2" >&2 || true
    exit 1
  }
}

expect_fail() {
  # $1=rc $2=log file
  [ "$1" -ne 0 ] || {
    printf '  expected non-zero exit, got 0; log follows:\n' >&2
    cat "$2" >&2 || true
    exit 1
  }
}

env_val() {
  # $1=env file $2=key（测试仅读取简单值/引号包裹值）
  sed -n "s/^$2=//p" "$1" | tail -n 1 | sed 's/^"//; s/"$//'
}

sha_file() {
  sha256sum "$1" | awk '{print $1}'
}

count_stub() {
  grep -Fc -- "$1" "$STUB_LOG" 2>/dev/null || true
}

expect_final_mode() {
  # $1=path $2=mode（仅在文件系统支持 POSIX 权限位时断言）
  if [ "$MODE_CHECK" = 1 ]; then
    _m=$(stat -c '%a' "$1" 2>/dev/null || true)
    [ "$_m" = "$2" ] || fail "mode of $1: expected $2, got ${_m:-unknown}"
  fi
}

setup_case() {
  CASE=$1
  TEST_BASE="$WORK/$CASE"
  TEST_ROOT="$TEST_BASE/root"
  TEST_STATE="$TEST_BASE/state"
  TEST_FIXTURES="$TEST_BASE/fixtures"
  TEST_LOG="$TEST_BASE/install.log"
  STUB_LOG="$TEST_BASE/stub.log"
  mkdir -p "$TEST_ROOT/run/systemd/system" "$TEST_ROOT/etc/systemd/system" \
    "$TEST_ROOT/var/lib" "$TEST_ROOT/opt" "$TEST_ROOT/root" "$TEST_STATE" "$TEST_FIXTURES"
  : >"$STUB_LOG"
  : >"$TEST_LOG"
  printf 'ok\n' >"$TEST_STATE/health_mode"
}

run_install() {
  # $1=log 文件，其余为安装脚本参数；环境变量由测试函数 export 后被继承
  _log=$1
  shift
  _prefix=${TEST_PATH_PREFIX:-$STUB_BIN}
  _rc=0
  (
    PATH="$_prefix:$ORIG_PATH"
    export PATH
    export ROLLCALL_INSTALL_TEST_ROOT="$TEST_ROOT"
    export STUB_STATE_DIR="$TEST_STATE"
    export STUB_FIXTURES="$TEST_FIXTURES"
    export STUB_ROOT="$TEST_ROOT"
    export STUB_LOG="$STUB_LOG"
    export STUB_REAL_CHMOD="$REAL_CHMOD"
    export STUB_REAL_CURL="$REAL_CURL"
    export ROLLCALL_HEALTH_TIMEOUT="${ROLLCALL_HEALTH_TIMEOUT:-1}"
    exec "$SH" "$INSTALL" "$@"
  ) >"$_log" 2>&1 || _rc=$?
  return "$_rc"
}

make_fixtures() {
  # $1=目录 $2=版本号；生成 4 架构伪二进制 + 一条无关的 agent 行，SHA256SUMS 用真实 sha256sum
  _dir=$1
  _ver=$2
  mkdir -p "$_dir"
  for _arch in amd64 arm64 arm 386; do
    _p="$_dir/rollcall-server-linux-$_arch"
    {
      printf '%s\n' '#!/bin/sh'
      printf '%s\n' 'if [ "${1:-}" = "-version" ]; then'
      printf '  echo "rollcall-server %s"\n' "$_ver"
      printf '%s\n' 'else'
      printf '  echo "fake rollcall-server %s (%s)"\n' "$_ver" "$_arch"
      printf '%s\n' 'fi'
    } >"$_p"
    chmod 0755 "$_p"
  done
  printf 'fake agent %s\n' "$_ver" >"$_dir/rollcall-agent-linux-amd64"
  (
    cd "$_dir" || exit 1
    sha256sum rollcall-server-linux-amd64 rollcall-server-linux-arm64 \
      rollcall-server-linux-arm rollcall-server-linux-386 \
      rollcall-agent-linux-amd64 >SHA256SUMS
  )
}

run_test() {
  _name=$1
  _fn=$2
  if [ -n "$FILTER" ]; then
    case "$_name" in
      *"$FILTER"*) ;;
      *) return 0 ;;
    esac
  fi
  TEST_NO=$((TEST_NO + 1))
  if ("$_fn"); then
    PASS=$((PASS + 1))
    printf 'ok %d - %s\n' "$TEST_NO" "$_name"
  else
    FAIL=$((FAIL + 1))
    printf 'FAIL %d - %s\n' "$TEST_NO" "$_name"
  fi
}

# ---------------------------------------------------------------------------
# PATH stubs（每个 stub 只实现安装脚本会用到的子集）
# ---------------------------------------------------------------------------

cat >"$STUB_BIN/id" <<'EOF'
#!/bin/sh
case "${1:-}" in
  -u)
    if [ "$#" -ge 2 ]; then
      if [ -f "$STUB_STATE_DIR/user_exists" ]; then echo 999; else exit 1; fi
    else
      echo "${FAKE_UID:-0}"
    fi
    ;;
  -g)
    if [ -f "$STUB_STATE_DIR/group_exists" ]; then echo 999; else exit 1; fi
    ;;
  -Gn)
    echo "rollcall"
    ;;
  *)
    exit 1
    ;;
esac
EOF

cat >"$STUB_BIN/uname" <<'EOF'
#!/bin/sh
case "${1:-}" in
  -s) printf '%s\n' "${FAKE_UNAME_S:-Linux}" ;;
  -m) printf '%s\n' "${FAKE_UNAME_M:-x86_64}" ;;
  *) printf '%s\n' "${FAKE_UNAME_S:-Linux}" ;;
esac
EOF

cat >"$STUB_BIN/getent" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "group" ] && [ "${2:-}" = "rollcall" ] && [ -f "$STUB_STATE_DIR/group_exists" ]; then
  echo "rollcall:x:999:"
  exit 0
fi
exit 2
EOF

cat >"$STUB_BIN/groupadd" <<'EOF'
#!/bin/sh
printf 'groupadd' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"
: >"$STUB_STATE_DIR/group_exists"
exit 0
EOF

cat >"$STUB_BIN/useradd" <<'EOF'
#!/bin/sh
printf 'useradd' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"
if [ -f "$STUB_STATE_DIR/user_exists" ]; then exit 9; fi
: >"$STUB_STATE_DIR/user_exists"
: >"$STUB_STATE_DIR/group_exists"
exit 0
EOF

cat >"$STUB_BIN/chown" <<'EOF'
#!/bin/sh
printf 'chown' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"
exit 0
EOF

cat >"$STUB_BIN/chmod" <<'EOF'
#!/bin/sh
printf 'chmod' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"
exec "$STUB_REAL_CHMOD" "$@"
EOF

cat >"$STUB_BIN/systemctl" <<'EOF'
#!/bin/sh
printf 'systemctl' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"
dir=$STUB_STATE_DIR
case "${1:-}" in
  show)
    if [ "${STUB_SYSTEMD_BROKEN:-0}" = 1 ]; then exit 1; fi
    echo "255"
    exit 0
    ;;
  is-active)
    if [ -f "$dir/service_active" ]; then exit 0; else exit 3; fi
    ;;
  is-enabled)
    if [ -f "$dir/service_enabled" ]; then exit 0; else exit 1; fi
    ;;
  daemon-reload)
    exit 0
    ;;
  enable)
    if [ "${2:-}" = "--now" ]; then
      : >"$dir/service_enabled"
      : >"$dir/service_active"
    else
      : >"$dir/service_enabled"
    fi
    exit 0
    ;;
  restart|start)
    : >"$dir/service_active"
    exit 0
    ;;
  stop)
    rm -f "$dir/service_active"
    exit 0
    ;;
  disable)
    rm -f "$dir/service_enabled"
    exit 0
    ;;
  status)
    echo "stub status: rollcall-server"
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
EOF

cat >"$STUB_BIN/journalctl" <<'EOF'
#!/bin/sh
printf 'journalctl' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"
echo "journal-stub: simulated log line for rollcall-server"
exit 0
EOF

cat >"$STUB_BIN/curl" <<'EOF'
#!/bin/sh
printf 'curl' >>"$STUB_LOG"
for a in "$@"; do printf ' %s' "$a" >>"$STUB_LOG"; done
printf '\n' >>"$STUB_LOG"

out=""
url=""
fmt=""
prev=""
for a in "$@"; do
  case "$prev" in
    -o) out=$a ;;
    -w) fmt=$a ;;
  esac
  case "$a" in
    http://*|https://*|file://*) url=$a ;;
  esac
  prev=$a
done
[ -n "$url" ] || { echo "curl stub: no URL in args" >&2; exit 2; }

case "$url" in
  */readyz)
    mode=$(cat "$STUB_STATE_DIR/health_mode" 2>/dev/null || printf 'ok')
    bin="$STUB_ROOT/opt/rollcall/rollcall-server"
    ver=""
    if [ -x "$bin" ]; then
      ver=$("$bin" -version 2>/dev/null | awk 'NR==1 {print $2}')
    fi
    case "$mode" in
      ok)
        printf '{"ready":true,"version":"%s"}\n' "$ver"
        exit 0
        ;;
      fail)
        exit 22
        ;;
      fail-if-version:*)
        bad=${mode#fail-if-version:}
        if [ "$ver" = "$bad" ]; then exit 22; fi
        printf '{"ready":true,"version":"%s"}\n' "$ver"
        exit 0
        ;;
      *)
        exit 22
        ;;
    esac
    ;;
  https://api.github.com/*)
    if [ -n "${STUB_API_FAIL:-}" ]; then exit 22; fi
    if [ -z "${STUB_API_TAG:-}" ]; then exit 22; fi
    printf '{"tag_name":"%s"}\n' "$STUB_API_TAG"
    exit 0
    ;;
  */releases/latest)
    if [ -n "${STUB_REDIRECT_URL:-}" ]; then
      printf '%s' "$STUB_REDIRECT_URL"
      exit 0
    fi
    exit 22
    ;;
esac

case "$url" in
  file://*)
    if [ "${STUB_USE_REAL_CURL:-0}" = 1 ] && [ -n "${STUB_REAL_CURL:-}" ]; then
      exec "$STUB_REAL_CURL" "$@"
    fi
    ;;
esac

base=${url##*/}
[ -n "$out" ] || { echo "curl stub: unexpected text fetch: $url" >&2; exit 22; }
if [ -f "$STUB_FIXTURES/$base" ]; then
  cp "$STUB_FIXTURES/$base" "$out" || exit 22
  exit 0
fi
echo "curl stub: 404 $url" >&2
exit 22
EOF

# 现有脚本自身的语法检查依赖真实工具
for _stub in id uname getent groupadd useradd chown chmod systemctl journalctl curl; do
  chmod 0755 "$STUB_BIN/$_stub"
done

# 端口权限位是否真实可见（MSYS/NTFS 上 chmod 不生效则跳过最终 mode 断言）
MODE_CHECK=0
_probe="$WORK/.mode-probe"
: >"$_probe"
chmod 0600 "$_probe" 2>/dev/null || true
if [ "$(stat -c '%a' "$_probe" 2>/dev/null || true)" = "600" ]; then MODE_CHECK=1; fi
rm -f "$_probe"
if [ "$MODE_CHECK" = 1 ]; then
  printf '# POSIX file mode assertions: enabled\n'
else
  printf '# POSIX file mode assertions: skipped on this filesystem (chmod calls still asserted)\n'
fi

# ---------------------------------------------------------------------------
# 测试用例
# ---------------------------------------------------------------------------

t_cli_syntax_help_version() {
  sh -n "$INSTALL" || fail "sh -n $INSTALL failed"
  sh -n "$TEST_SELF" || fail "sh -n $TEST_SELF failed"
  if command -v dash >/dev/null 2>&1; then
    dash -n "$INSTALL" || fail "dash -n $INSTALL failed"
  fi

  out=$(sh "$INSTALL" --help)
  expect_contains "$out" "用法:"
  expect_contains "$out" "--version <vX.Y.Z>"
  expect_contains "$out" "ROLLCALL_RELEASE_BASE_URL"
  expect_contains "$out" "ROLLCALL_INSTALL_TEST_ROOT"
  expect_contains "$out" "/var/lib/rollcall"

  v=$(sh "$INSTALL" --version)
  expect_contains "$v" "rollcall-install.sh"
  v2=$(sh "$INSTALL" -V)
  expect_eq "$v" "$v2" "--version 与 -V 应一致"
  v3=$(dash "$INSTALL" --version 2>/dev/null || sh "$INSTALL" --version)
  expect_eq "$v" "$v3" "dash --version 应一致"

  rc=0
  sh "$INSTALL" --version --help >"$WORK/cli1.log" 2>&1 || rc=$?
  expect_fail "$rc" "$WORK/cli1.log"
  expect_contains "$(cat "$WORK/cli1.log")" "需要一个版本号"

  rc=0
  sh "$INSTALL" --definitely-unknown >"$WORK/cli2.log" 2>&1 || rc=$?
  expect_fail "$rc" "$WORK/cli2.log"
  expect_contains "$(cat "$WORK/cli2.log")" "未知选项"
}

t_fresh_install() {
  setup_case fresh
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export ROLLCALL_ADDR=0.0.0.0:19081
  export ROLLCALL_ALLOW_INSECURE=1
  export ROLLCALL_ADMIN_USER=ops
  export ROLLCALL_ADMIN_EMAIL=ops@example.com
  export ROLLCALL_TIMEZONE=Asia/Shanghai

  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  UNIT_FILE="$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  BIN="$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_file "$ENV_FILE"
  expect_file "$UNIT_FILE"
  expect_file "$BIN"
  expect_dir "$TEST_ROOT/var/lib/rollcall"
  expect_absent "$TEST_ROOT/opt/rollcall/data"
  expect_absent "$BIN.prev"
  expect_absent "$TEST_ROOT/etc/rollcall/server.env"

  # env 内容与随机密码
  expect_line "$ENV_FILE" "ROLLCALL_ADDR=0.0.0.0:19081"
  expect_line "$ENV_FILE" "ROLLCALL_DATA=/var/lib/rollcall"
  expect_line "$ENV_FILE" "ROLLCALL_ADMIN_USER=ops"
  expect_line "$ENV_FILE" "ROLLCALL_ADMIN_EMAIL=ops@example.com"
  expect_line "$ENV_FILE" "ROLLCALL_ALLOW_INSECURE=1"
  expect_line "$ENV_FILE" "ROLLCALL_TIMEZONE=Asia/Shanghai"
  if grep -q '^ROLLCALL_TLS_CERT=' "$ENV_FILE"; then fail "fresh env should not set ROLLCALL_TLS_CERT"; fi
  pw=$(env_val "$ENV_FILE" ROLLCALL_ADMIN_PASSWORD)
  [ "${#pw}" -eq 48 ] || fail "generated password length: expected 48, got ${#pw}"
  case "$pw" in *[!0-9a-f]*) fail "generated password should be hex" ;; esac

  # 二进制 / 单元 / 权限
  expect_eq "$("$BIN" -version)" "rollcall-server v1.0.0"
  expect_contains_file "$UNIT_FILE" "EnvironmentFile=/etc/rollcall/rollcall.env"
  expect_contains_file "$UNIT_FILE" "ExecStart=/opt/rollcall/rollcall-server"
  expect_line "$UNIT_FILE" "User=rollcall"
  expect_line "$UNIT_FILE" "Group=rollcall"
  expect_line "$UNIT_FILE" "ReadWritePaths=/var/lib/rollcall"
  expect_line "$UNIT_FILE" "ProtectSystem=strict"
  expect_line "$UNIT_FILE" "PrivateTmp=true"
  expect_line "$UNIT_FILE" "Restart=always"
  expect_line "$UNIT_FILE" "WantedBy=multi-user.target"
  expect_not_contains_file "$UNIT_FILE" "-data /opt/rollcall/data"

  expect_stub_contains "groupadd --system rollcall"
  expect_stub_contains "useradd --system --gid rollcall --home-dir /opt/rollcall --no-create-home --shell "
  expect_stub_contains "chown rollcall:rollcall $TEST_ROOT/var/lib/rollcall"
  expect_stub_contains "chmod 0700 $TEST_ROOT/var/lib/rollcall"
  expect_stub_contains "chmod 0600 $TEST_ROOT/etc/rollcall/.rollcall.env."
  expect_stub_contains "chmod 0644 $TEST_ROOT/etc/systemd/system/.rollcall-server.service."
  expect_stub_contains "systemctl daemon-reload"
  expect_stub_contains "systemctl enable --now rollcall-server"
  expect_stub_contains "https://github.com/motao123/rollcall/releases/download/v1.0.0/SHA256SUMS"
  expect_stub_contains "https://github.com/motao123/rollcall/releases/download/v1.0.0/rollcall-server-linux-amd64"
  expect_stub_contains "curl -fsS --max-time 3 http://127.0.0.1:19081/readyz"
  expect_stub_not_contains "systemctl restart"
  expect_stub_not_contains "releases/download/v1.0.0/rollcall-server-linux-arm64"
  expect_file "$TEST_STATE/service_enabled"
  expect_file "$TEST_STATE/service_active"

  expect_final_mode "$ENV_FILE" 600
  expect_final_mode "$TEST_ROOT/var/lib/rollcall" 700
  expect_final_mode "$UNIT_FILE" 644
  expect_final_mode "$BIN" 755

  # 输出
  expect_contains "$out" "安装/更新完成"
  expect_contains "$out" "初始管理员: ops"
  expect_contains "$out" "初始密码: $pw"
  expect_contains "$out" "仅本次显示一次"
  expect_contains "$out" "概览"
  expect_contains "$out" "接入节点"
  expect_contains "$out" "https://status.example.com"
  expect_contains "$out" "反向代理"
  expect_contains "$out" "内置 TLS"
  expect_contains "$out" "0.0.0.0:19081"
}

t_reinstall_same_version() {
  setup_case reinstall
  make_fixtures "$TEST_FIXTURES" v1.0.0
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"

  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  BIN="$TEST_ROOT/opt/rollcall/rollcall-server"
  ENV_BEFORE=$(sha_file "$ENV_FILE")
  BIN_BEFORE=$(sha_file "$BIN")
  PW=$(env_val "$ENV_FILE" ROLLCALL_ADMIN_PASSWORD)
  : >"$STUB_LOG"

  # 传入不同地址/密码应被忽略；不得下载、替换或重启
  export ROLLCALL_VERSION=v1.0.0
  export ROLLCALL_ADDR=127.0.0.1:19099
  export ROLLCALL_ADMIN_PASSWORD=ignored-password-12345
  : >"$TEST_LOG"
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_eq "$(sha_file "$ENV_FILE")" "$ENV_BEFORE" "重复安装不应改动 env"
  expect_eq "$(sha_file "$BIN")" "$BIN_BEFORE" "重复安装不应替换二进制"
  expect_eq "$(env_val "$ENV_FILE" ROLLCALL_ADDR)" "127.0.0.1:19080" "已有 env 的 ADDR 不应被覆盖"
  expect_eq "$(env_val "$ENV_FILE" ROLLCALL_ADMIN_PASSWORD)" "$PW"
  expect_absent "$BIN.prev"
  expect_eq "$(env_val "$ENV_FILE" ROLLCALL_DATA)" "/var/lib/rollcall"

  expect_stub_contains "systemctl show -p Version --value"
  expect_stub_not_contains "releases/download"
  expect_stub_not_contains "systemctl enable"
  expect_stub_not_contains "systemctl restart"
  expect_stub_not_contains "systemctl daemon-reload"
  expect_stub_not_contains "useradd"
  expect_stub_contains "curl -fsS --max-time 3 http://127.0.0.1:19080/readyz"

  expect_contains "$out" "忽略本次传入"
  expect_contains "$out" "跳过下载"
  expect_contains "$out" "跳过重启"
  expect_contains "$out" "已安装且服务健康"
  expect_not_contains "$out" "$PW" "重复安装不应打印已有密码"
  expect_not_contains "$out" "ignored-password-12345"
  expect_contains "$out" "不重复显示密码"
  expect_file "$TEST_STATE/service_active"
}

t_provided_password_and_env_quoting() {
  setup_case quoting
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export ROLLCALL_ADMIN_USER='ops admin'
  export ROLLCALL_ADMIN_PASSWORD='S3cret "quoted" \ value 123'
  export ROLLCALL_PANEL_LINK='https://panel.example.test/path?x=1&y=2'
  export ROLLCALL_TRUSTED_PROXIES='127.0.0.1/32,10.0.0.0/8'
  export ROLLCALL_UPDATE_CHECK=true
  export ROLLCALL_ALLOW_PRIVATE_PROBES=1
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_file "$ENV_FILE"
  expect_line "$ENV_FILE" 'ROLLCALL_ADMIN_USER="ops admin"'
  expect_line "$ENV_FILE" 'ROLLCALL_ADMIN_PASSWORD="S3cret \"quoted\" \\ value 123"'
  expect_line "$ENV_FILE" 'ROLLCALL_PANEL_LINK="https://panel.example.test/path?x=1&y=2"'
  expect_line "$ENV_FILE" 'ROLLCALL_TRUSTED_PROXIES=127.0.0.1/32,10.0.0.0/8'
  expect_line "$ENV_FILE" 'ROLLCALL_UPDATE_CHECK=1'
  expect_line "$ENV_FILE" 'ROLLCALL_ALLOW_PRIVATE_PROBES=1'

  expect_contains "$out" "初始管理员: ops admin"
  expect_contains "$out" "由 ROLLCALL_ADMIN_PASSWORD 提供"
  expect_contains "$out" "对外地址（ROLLCALL_PANEL_LINK）: https://panel.example.test/path?x=1&y=2"
  expect_not_contains "$out" 'S3cret "quoted"'
  expect_not_contains "$out" "value 123"
  expect_stub_contains "curl -fsS --max-time 3 http://127.0.0.1:19080/readyz"
}

t_upgrade_preserves_data_and_env() {
  setup_case upgrade
  make_fixtures "$TEST_FIXTURES" v1.0.0
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"

  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  BIN="$TEST_ROOT/opt/rollcall/rollcall-server"
  DATA_MARK="$TEST_ROOT/var/lib/rollcall/state.json"
  printf '{"schemaVersion":4,"marker":"keep-me"}\n' >"$DATA_MARK"
  printf '\n# 手工追加的设置\nROLLCALL_TIMEZONE=Asia/Shanghai\n' >>"$ENV_FILE"
  ENV_BEFORE=$(sha_file "$ENV_FILE")
  DATA_BEFORE=$(sha_file "$DATA_MARK")
  PW=$(env_val "$ENV_FILE" ROLLCALL_ADMIN_PASSWORD)

  make_fixtures "$TEST_FIXTURES" v1.1.0
  : >"$STUB_LOG"
  : >"$TEST_LOG"
  export ROLLCALL_VERSION=v1.1.0
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_eq "$("$BIN" -version)" "rollcall-server v1.1.0"
  expect_file "$BIN.prev"
  expect_eq "$("$BIN.prev" -version)" "rollcall-server v1.0.0"
  expect_eq "$(sha_file "$ENV_FILE")" "$ENV_BEFORE" "升级不应改动已有 env"
  expect_eq "$(sha_file "$DATA_MARK")" "$DATA_BEFORE" "升级不应改动数据目录"
  expect_contains_file "$ENV_FILE" "ROLLCALL_TIMEZONE=Asia/Shanghai"

  expect_stub_contains "systemctl enable rollcall-server"
  expect_stub_not_contains "systemctl enable --now rollcall-server"
  expect_stub_contains "systemctl restart rollcall-server"
  expect_stub_not_contains "systemctl daemon-reload"
  expect_stub_contains "releases/download/v1.1.0/rollcall-server-linux-amd64"
  expect_stub_contains "curl -fsS --max-time 3 http://127.0.0.1:19080/readyz"
  expect_eq "$(count_stub "systemctl restart rollcall-server")" "1"

  expect_contains "$out" "v1.0.0 -> v1.1.0"
  expect_contains "$out" "旧版本备份"
  expect_contains "$out" ".prev"
  expect_not_contains "$out" "$PW" "升级输出不应打印已有密码"
  expect_file "$TEST_STATE/service_active"
}

t_upgrade_rollback_on_failure() {
  setup_case rollback
  make_fixtures "$TEST_FIXTURES" v1.0.0
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"

  BIN="$TEST_ROOT/opt/rollcall/rollcall-server"
  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  ENV_BEFORE=$(sha_file "$ENV_FILE")
  PW=$(env_val "$ENV_FILE" ROLLCALL_ADMIN_PASSWORD)
  printf 'rollback-data\n' >"$TEST_ROOT/var/lib/rollcall/state.json"
  DATA_BEFORE=$(sha_file "$TEST_ROOT/var/lib/rollcall/state.json")

  printf 'fail-if-version:v1.1.0\n' >"$TEST_STATE/health_mode"
  make_fixtures "$TEST_FIXTURES" v1.1.0
  : >"$STUB_LOG"
  : >"$TEST_LOG"
  export ROLLCALL_VERSION=v1.1.0
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_eq "$("$BIN" -version)" "rollcall-server v1.0.0" "失败后应恢复旧二进制"
  expect_eq "$("$BIN.prev" -version)" "rollcall-server v1.0.0"
  expect_eq "$(sha_file "$ENV_FILE")" "$ENV_BEFORE"
  expect_eq "$(sha_file "$TEST_ROOT/var/lib/rollcall/state.json")" "$DATA_BEFORE"
  expect_eq "$(count_stub "systemctl restart rollcall-server")" "2" "升级 restart + 回滚 restart"
  expect_file "$TEST_STATE/service_active"
  expect_file "$TEST_STATE/service_enabled"

  expect_contains "$out" "自动回滚"
  expect_contains "$out" "旧版本"
  expect_contains "$out" "journalctl -u rollcall-server"
  expect_not_contains "$out" "$PW"
}

t_first_install_failure_stops_service() {
  setup_case firstfail
  make_fixtures "$TEST_FIXTURES" v1.1.0
  printf 'fail\n' >"$TEST_STATE/health_mode"
  rc=0
  run_install "$TEST_LOG" --version v1.1.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  BIN="$TEST_ROOT/opt/rollcall/rollcall-server"
  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_file "$BIN"
  expect_file "$ENV_FILE"
  expect_file "$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  expect_absent "$BIN.prev"
  expect_absent "$TEST_STATE/service_active"
  expect_absent "$TEST_STATE/service_enabled"

  expect_stub_contains "systemctl enable --now rollcall-server"
  expect_stub_contains "systemctl stop rollcall-server"
  expect_stub_contains "systemctl disable rollcall-server"
  expect_stub_not_contains "systemctl restart rollcall-server"
  expect_eq "$(count_stub "systemctl stop rollcall-server")" "1"

  expect_contains "$out" "首次安装"
  expect_contains "$out" "停止并禁用"
  expect_contains "$out" "journalctl -u rollcall-server"
  expect_not_contains "$out" "自动回滚"
}

t_rollback_when_service_was_stopped() {
  setup_case rollback_stopped
  make_fixtures "$TEST_FIXTURES" v1.0.0
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"

  # 模拟“服务原本已启用但当前停止”：升级失败后应回滚二进制并保持停止，不留下新进程。
  rm -f "$TEST_STATE/service_active"
  printf 'fail-if-version:v1.1.0\n' >"$TEST_STATE/health_mode"
  make_fixtures "$TEST_FIXTURES" v1.1.0
  : >"$STUB_LOG"
  : >"$TEST_LOG"
  export ROLLCALL_VERSION=v1.1.0
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  BIN="$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_eq "$("$BIN" -version)" "rollcall-server v1.0.0"
  expect_eq "$("$BIN.prev" -version)" "rollcall-server v1.0.0"
  expect_absent "$TEST_STATE/service_active"
  expect_file "$TEST_STATE/service_enabled"
  expect_stub_contains "systemctl enable --now rollcall-server"
  expect_stub_contains "systemctl stop rollcall-server"
  expect_stub_not_contains "systemctl restart rollcall-server"
  expect_eq "$(count_stub "systemctl disable rollcall-server")" "0" "原本已启用，回滚后不应被禁用"
  expect_contains "$out" "服务在本次操作前未运行"
  expect_contains "$out" "已恢复旧版本二进制"
  expect_contains "$out" "journalctl -u rollcall-server"
}

t_checksum_mismatch_aborts() {
  setup_case mismatch
  make_fixtures "$TEST_FIXTURES" v1.0.0
  printf 'tampered\n' >>"$TEST_FIXTURES/rollcall-server-linux-amd64"
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_contains "$out" "SHA-256 校验失败"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server.prev"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  expect_absent "$TEST_ROOT/var/lib/rollcall"
  expect_absent "$TEST_STATE/user_exists"
  expect_stub_contains "releases/download/v1.0.0/rollcall-server-linux-amd64"
  expect_stub_not_contains "useradd"
  expect_stub_not_contains "systemctl enable"
  expect_stub_not_contains "systemctl restart"
  expect_stub_not_contains "chmod 0700 $TEST_ROOT/var/lib/rollcall"
  expect_absent "$TEST_ROOT/opt/rollcall"
}

t_missing_checksum_entry_aborts() {
  setup_case missing_sum
  make_fixtures "$TEST_FIXTURES" v1.0.0
  grep -v 'rollcall-server-linux-amd64$' "$TEST_FIXTURES/SHA256SUMS" >"$TEST_FIXTURES/SHA256SUMS.tmp"
  mv "$TEST_FIXTURES/SHA256SUMS.tmp" "$TEST_FIXTURES/SHA256SUMS"
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_contains "$out" "SHA256SUMS 中找不到 rollcall-server-linux-amd64"
  expect_stub_contains "releases/download/v1.0.0/SHA256SUMS"
  expect_stub_not_contains "releases/download/v1.0.0/rollcall-server-linux-amd64"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  expect_stub_not_contains "useradd"
  expect_stub_not_contains "systemctl enable"
}

t_missing_version_aborts() {
  setup_case missing_version
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v9.9.9 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_contains "$out" "下载 SHA256SUMS 失败"
  expect_contains "$out" "v9.9.9"
  expect_stub_contains "releases/download/v9.9.9/SHA256SUMS"
  expect_absent "$TEST_ROOT/opt/rollcall"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  expect_stub_not_contains "useradd"
  expect_stub_not_contains "systemctl enable"
}

t_latest_via_api() {
  setup_case latest_api
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export STUB_API_TAG=v1.0.0
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_stub_contains "https://api.github.com/repos/motao123/rollcall/releases/latest"
  expect_stub_contains "https://github.com/motao123/rollcall/releases/download/v1.0.0/SHA256SUMS"
  expect_stub_contains "https://github.com/motao123/rollcall/releases/download/v1.0.0/rollcall-server-linux-amd64"
  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"
  expect_contains "$out" "最新版本: v1.0.0"
  expect_contains "$out" "安装/更新完成"
}

t_latest_via_redirect_fallback() {
  setup_case latest_redirect
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export STUB_API_FAIL=1
  export STUB_REDIRECT_URL=https://github.com/motao123/rollcall/releases/tag/v1.0.0
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_stub_contains "https://api.github.com/repos/motao123/rollcall/releases/latest"
  expect_stub_contains "https://github.com/motao123/rollcall/releases/latest"
  expect_stub_contains "https://github.com/motao123/rollcall/releases/download/v1.0.0/rollcall-server-linux-amd64"
  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"
  expect_contains "$out" "最新版本: v1.0.0"
}

t_base_url_explicit_and_placeholder() {
  setup_case base_explicit
  make_fixtures "$TEST_FIXTURES" v1.0.0
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 --base-url https://mirror.example.test/rollcall/v1.0.0/ || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  expect_stub_contains "https://mirror.example.test/rollcall/v1.0.0/SHA256SUMS"
  expect_stub_contains "https://mirror.example.test/rollcall/v1.0.0/rollcall-server-linux-amd64"
  expect_stub_not_contains "api.github.com"
  expect_stub_not_contains "github.com/motao123"
  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"

  setup_case base_placeholder
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export STUB_API_TAG=v1.0.0
  export ROLLCALL_RELEASE_BASE_URL='https://mirror.example.test/rollcall/{version}'
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  expect_stub_contains "https://mirror.example.test/rollcall/v1.0.0/SHA256SUMS"
  expect_stub_contains "https://mirror.example.test/rollcall/v1.0.0/rollcall-server-linux-amd64"
  expect_stub_contains "https://api.github.com/repos/motao123/rollcall/releases/latest"
  expect_stub_not_contains "github.com/motao123/rollcall/releases/download"
  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"
  expect_contains "$(cat "$TEST_LOG")" "最新版本: v1.0.0"
}

t_base_url_latest_mirror_without_version() {
  setup_case base_mirror_latest
  make_fixtures "$TEST_FIXTURES" v1.2.0
  export STUB_API_FAIL=1
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --base-url https://mirror.example.test/rollcall-latest || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_stub_contains "https://mirror.example.test/rollcall-latest/SHA256SUMS"
  expect_stub_contains "https://mirror.example.test/rollcall-latest/rollcall-server-linux-amd64"
  expect_stub_not_contains "api.github.com"
  expect_stub_not_contains "github.com/motao123"
  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.2.0"
  expect_contains "$out" "根据二进制自报版本确定目标版本: v1.2.0"
  expect_contains "$out" "安装/更新完成"
}

t_real_curl_file_download() {
  setup_case real_curl
  make_fixtures "$TEST_FIXTURES" v1.0.0
  if [ -z "$REAL_CURL" ]; then
    printf '  skip: real curl not available\n'
    return 0
  fi
  case "$TEST_FIXTURES" in
    *' '*) printf '  skip: fixture path contains spaces\n'; return 0 ;;
  esac
  url=""
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*)
      if command -v cygpath >/dev/null 2>&1; then
        url="file:///$(cygpath -m "$TEST_FIXTURES")"
      fi
      ;;
    *)
      url="file://$TEST_FIXTURES"
      ;;
  esac
  if [ -z "$url" ]; then
    printf '  skip: cannot build file:// URL\n'
    return 0
  fi
  export STUB_USE_REAL_CURL=1
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 --base-url "$url" || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  expect_stub_contains "$url/SHA256SUMS"
  expect_stub_contains "$url/rollcall-server-linux-amd64"
  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"
  expect_file "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_file "$TEST_STATE/service_active"
}

t_arch_mapping() {
  for pair in "x86_64 amd64" "aarch64 arm64" "armv7l arm" "i686 386"; do
    machine=${pair%% *}
    expected=${pair#* }
    setup_case "arch_$expected"
    make_fixtures "$TEST_FIXTURES" v1.0.0
    export FAKE_UNAME_M="$machine"
    : >"$STUB_LOG"
    rc=0
    run_install "$TEST_LOG" --version v1.0.0 || rc=$?
    expect_ok "$rc" "$TEST_LOG"
    expect_stub_contains "releases/download/v1.0.0/rollcall-server-linux-$expected"
    expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"
  done
  setup_case arch_unsupported
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export FAKE_UNAME_M=riscv64
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")
  expect_contains "$out" "不支持的 CPU 架构"
  expect_stub_not_contains "curl "
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
}

t_non_root_guard() {
  setup_case nonroot
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export FAKE_UID=1000
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")
  expect_contains "$out" "请使用 root 运行"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_STATE/user_exists"
  expect_stub_not_contains "curl "
  expect_stub_not_contains "systemctl"
}

t_platform_and_systemd_guards() {
  setup_case nonlinux
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export FAKE_UNAME_S=Darwin
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "仅支持 Linux"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_stub_not_contains "curl "
  unset FAKE_UNAME_S

  setup_case no_systemctl
  make_fixtures "$TEST_FIXTURES" v1.0.0
  nosys="$TEST_BASE/nosys-bin"
  mkdir -p "$nosys"
  for f in "$STUB_BIN"/*; do
    b=${f##*/}
    if [ "$b" != "systemctl" ]; then ln -s "$f" "$nosys/$b"; fi
  done
  TEST_PATH_PREFIX=$nosys
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  unset TEST_PATH_PREFIX
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "未找到 systemctl"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_stub_not_contains "curl "

  setup_case no_systemd_runtime
  make_fixtures "$TEST_FIXTURES" v1.0.0
  rm -rf "$TEST_ROOT/run/systemd"
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "未检测到运行中的 systemd"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_stub_not_contains "curl "

  setup_case systemd_broken
  make_fixtures "$TEST_FIXTURES" v1.0.0
  export STUB_SYSTEMD_BROKEN=1
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  unset STUB_SYSTEMD_BROKEN
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "无法连接 systemd"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_stub_not_contains "curl "
}

t_legacy_layout_refused() {
  setup_case legacy_data
  make_fixtures "$TEST_FIXTURES" v1.0.0
  mkdir -p "$TEST_ROOT/opt/rollcall/data"
  printf '{"schemaVersion":4}\n' >"$TEST_ROOT/opt/rollcall/data/state.json"
  cp "$TEST_FIXTURES/rollcall-server-linux-amd64" "$TEST_ROOT/opt/rollcall/rollcall-server"
  chmod 0755 "$TEST_ROOT/opt/rollcall/rollcall-server"
  OLD_BIN=$(sha_file "$TEST_ROOT/opt/rollcall/rollcall-server")
  OLD_DATA=$(sha_file "$TEST_ROOT/opt/rollcall/data/state.json")
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")
  expect_contains "$out" "旧版部署数据"
  expect_contains "$out" "/opt/rollcall/data"
  expect_eq "$(sha_file "$TEST_ROOT/opt/rollcall/rollcall-server")" "$OLD_BIN"
  expect_eq "$(sha_file "$TEST_ROOT/opt/rollcall/data/state.json")" "$OLD_DATA"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server.prev"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  expect_stub_not_contains "curl "
  expect_stub_not_contains "useradd"
  expect_stub_not_contains "systemctl enable"

  setup_case legacy_env
  make_fixtures "$TEST_FIXTURES" v1.0.0
  mkdir -p "$TEST_ROOT/etc/rollcall"
  printf "ROLLCALL_ADMIN_PASSWORD='old-secret-password'\n" >"$TEST_ROOT/etc/rollcall/server.env"
  chmod 0600 "$TEST_ROOT/etc/rollcall/server.env"
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")
  expect_contains "$out" "旧版配置"
  expect_contains "$out" "/etc/rollcall/server.env"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_stub_not_contains "curl "
  expect_stub_not_contains "useradd"
  expect_stub_not_contains "systemctl enable"
}

t_legacy_data_allowed_via_existing_env() {
  setup_case legacy_adopt
  make_fixtures "$TEST_FIXTURES" v1.0.0
  mkdir -p "$TEST_ROOT/opt/rollcall/data" "$TEST_ROOT/etc/rollcall"
  printf 'legacy-state-keep\n' >"$TEST_ROOT/opt/rollcall/data/state.json"
  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  printf '%s\n' \
    'ROLLCALL_ADDR=127.0.0.1:19080' \
    'ROLLCALL_DATA=/opt/rollcall/data' \
    'ROLLCALL_ADMIN_PASSWORD=legacy-secret-12345' >"$ENV_FILE"
  chmod 0600 "$ENV_FILE"
  ENV_BEFORE=$(sha_file "$ENV_FILE")
  DATA_BEFORE=$(sha_file "$TEST_ROOT/opt/rollcall/data/state.json")
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_eq "$("$TEST_ROOT/opt/rollcall/rollcall-server" -version)" "rollcall-server v1.0.0"
  expect_eq "$(sha_file "$ENV_FILE")" "$ENV_BEFORE" "不应改写已有 env"
  expect_eq "$(sha_file "$TEST_ROOT/opt/rollcall/data/state.json")" "$DATA_BEFORE"
  expect_absent "$TEST_ROOT/var/lib/rollcall"
  expect_line "$TEST_ROOT/etc/systemd/system/rollcall-server.service" "ReadWritePaths=/opt/rollcall/data"
  expect_stub_contains "chown rollcall:rollcall $TEST_ROOT/opt/rollcall/data"
  expect_stub_contains "chmod 0700 $TEST_ROOT/opt/rollcall/data"
  expect_stub_contains "curl -fsS --max-time 3 http://127.0.0.1:19080/readyz"
  expect_contains "$out" "数据目录: /opt/rollcall/data"
  expect_not_contains "$out" "legacy-secret-12345"
}

t_existing_env_preserved_and_tls_health() {
  setup_case existing_tls
  make_fixtures "$TEST_FIXTURES" v1.0.0
  mkdir -p "$TEST_ROOT/etc/rollcall"
  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  printf '%s\n' \
    '# existing operator config' \
    'ROLLCALL_ADDR="127.0.0.1:19081"' \
    'ROLLCALL_DATA=/var/lib/rollcall' \
    'ROLLCALL_ADMIN_USER=ops' \
    'ROLLCALL_ADMIN_PASSWORD="existing-secret-12345"' \
    'ROLLCALL_TLS_CERT=/etc/rollcall/tls/cert.pem' \
    'ROLLCALL_TLS_KEY=/etc/rollcall/tls/key.pem' >"$ENV_FILE"
  chmod 0644 "$ENV_FILE"
  ENV_BEFORE=$(sha_file "$ENV_FILE")
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_eq "$(sha_file "$ENV_FILE")" "$ENV_BEFORE" "已有 env 内容不应被改写"
  expect_stub_contains "chmod 0600 $ENV_FILE"
  expect_final_mode "$ENV_FILE" 600
  expect_stub_contains "curl -kfsS --max-time 3 https://127.0.0.1:19081/readyz"
  expect_stub_not_contains "curl -fsS --max-time 3 http://127.0.0.1:19081/readyz"
  expect_line "$TEST_ROOT/etc/systemd/system/rollcall-server.service" "ReadWritePaths=/var/lib/rollcall"
  expect_file "$TEST_ROOT/opt/rollcall/rollcall-server"
  expect_contains "$out" "内置 TLS: 已启用"
  expect_contains "$out" "不重复显示密码"
  expect_contains "$out" "管理员用户（env 配置值）: ops"
  expect_not_contains "$out" "existing-secret-12345" "已有密码不应被打印/回显"
  expect_not_contains "$out" "初始密码:"
}

t_existing_env_missing_data_line_appended() {
  setup_case env_append
  make_fixtures "$TEST_FIXTURES" v1.0.0
  mkdir -p "$TEST_ROOT/etc/rollcall"
  ENV_FILE="$TEST_ROOT/etc/rollcall/rollcall.env"
  printf '%s\n' \
    'ROLLCALL_ADDR=127.0.0.1:19082' \
    'ROLLCALL_ADMIN_PASSWORD=existing-secret-12345' >"$ENV_FILE"
  chmod 0600 "$ENV_FILE"
  ENV_BEFORE=$(sha_file "$ENV_FILE")
  : >"$STUB_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  expect_ok "$rc" "$TEST_LOG"
  out=$(cat "$TEST_LOG")

  expect_contains_file "$ENV_FILE" "ROLLCALL_ADDR=127.0.0.1:19082"
  expect_contains_file "$ENV_FILE" "ROLLCALL_ADMIN_PASSWORD=existing-secret-12345"
  expect_eq "$(env_val "$ENV_FILE" ROLLCALL_DATA)" "/var/lib/rollcall"
  [ "$(sha_file "$ENV_FILE")" != "$ENV_BEFORE" ] || fail "missing ROLLCALL_DATA should have been appended"
  expect_stub_contains "curl -fsS --max-time 3 http://127.0.0.1:19082/readyz"
  expect_line "$TEST_ROOT/etc/systemd/system/rollcall-server.service" "ReadWritePaths=/var/lib/rollcall"
  expect_contains "$out" "已追加 ROLLCALL_DATA=/var/lib/rollcall"
  expect_not_contains "$out" "existing-secret-12345"
  expect_not_contains "$out" "初始密码:"
}

t_invalid_inputs() {
  setup_case invalid
  make_fixtures "$TEST_FIXTURES" v1.0.0

  : >"$TEST_LOG"
  rc=0
  run_install "$TEST_LOG" --version not-a-version || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "版本号格式无效"
  expect_stub_not_contains "curl "

  : >"$TEST_LOG"
  rc=0
  run_install "$TEST_LOG" --version --base-url https://example.test/x || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "需要一个版本号"

  : >"$TEST_LOG"
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 --base-url ftp://example.test/x || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "必须是 https://"
  expect_stub_not_contains "curl "

  : >"$TEST_LOG"
  rc=0
  run_install "$TEST_LOG" --bogus || rc=$?
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "未知选项"

  : >"$TEST_LOG"
  export ROLLCALL_ADMIN_PASSWORD=short
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  unset ROLLCALL_ADMIN_PASSWORD
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "至少需要 12 位"
  expect_stub_not_contains "curl "

  : >"$TEST_LOG"
  export ROLLCALL_TLS_CERT=/etc/rollcall/tls/cert.pem
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  unset ROLLCALL_TLS_CERT
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "必须同时设置"
  expect_stub_not_contains "curl "

  : >"$TEST_LOG"
  export ROLLCALL_ALLOW_INSECURE=maybe
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  unset ROLLCALL_ALLOW_INSECURE
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "不是合法布尔值"
  expect_stub_not_contains "curl "

  : >"$TEST_LOG"
  export ROLLCALL_ADDR=127.0.0.1
  rc=0
  run_install "$TEST_LOG" --version v1.0.0 || rc=$?
  unset ROLLCALL_ADDR
  expect_fail "$rc" "$TEST_LOG"
  expect_contains "$(cat "$TEST_LOG")" "必须包含端口"
  expect_stub_not_contains "curl "

  expect_absent "$TEST_ROOT/opt/rollcall"
  expect_absent "$TEST_ROOT/etc/rollcall/rollcall.env"
  expect_absent "$TEST_ROOT/etc/systemd/system/rollcall-server.service"
  expect_absent "$TEST_STATE/user_exists"
  expect_stub_not_contains "useradd"
  expect_stub_not_contains "systemctl enable"
}

# ---------------------------------------------------------------------------
# 运行
# ---------------------------------------------------------------------------

printf '# Rollcall install script tests (SH=%s, INSTALL=%s)\n' "$SH" "$INSTALL"
run_test "CLI syntax / help / version / unknown option" t_cli_syntax_help_version
run_test "fresh install (env overrides, generated password, unit, health)" t_fresh_install
run_test "reinstall same version is a no-op and preserves env" t_reinstall_same_version
run_test "provided password is not echoed; env quoting/normalization" t_provided_password_and_env_quoting
run_test "upgrade preserves data/env and creates .prev" t_upgrade_preserves_data_and_env
run_test "failed upgrade auto-rolls back to .prev" t_upgrade_rollback_on_failure
run_test "failed upgrade from stopped service rolls back and stays stopped" t_rollback_when_service_was_stopped
run_test "failed first install stops and disables service" t_first_install_failure_stops_service
run_test "checksum mismatch aborts before touching system" t_checksum_mismatch_aborts
run_test "missing checksum entry aborts before binary download" t_missing_checksum_entry_aborts
run_test "missing version gives clear download error" t_missing_version_aborts
run_test "latest version via GitHub API" t_latest_via_api
run_test "latest version via releases/latest redirect fallback" t_latest_via_redirect_fallback
run_test "custom base URL (explicit and {version} placeholder)" t_base_url_explicit_and_placeholder
run_test "custom latest mirror without version" t_base_url_latest_mirror_without_version
run_test "real curl file:// download" t_real_curl_file_download
run_test "architecture mapping (amd64/arm64/arm/386) + unsupported" t_arch_mapping
run_test "non-root guard" t_non_root_guard
run_test "non-Linux / missing systemd guards" t_platform_and_systemd_guards
run_test "legacy layout (data dir / server.env) refused untouched" t_legacy_layout_refused
run_test "legacy data allowed when existing env points ROLLCALL_DATA at it" t_legacy_data_allowed_via_existing_env
run_test "existing env preserved; TLS https health check; no password echo" t_existing_env_preserved_and_tls_health
run_test "existing env without ROLLCALL_DATA gets default appended only" t_existing_env_missing_data_line_appended
run_test "invalid inputs fail before network/system changes" t_invalid_inputs

printf '\n# RESULT: %d passed, %d failed, %d total\n' "$PASS" "$FAIL" "$TEST_NO"
[ "$FAIL" -eq 0 ]
