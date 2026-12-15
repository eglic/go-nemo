#!/usr/bin/env bash
# nemo Web 控制台本地开发脚本。
#
# 在 D:\Temp\nemo-dev-web 里准备独立环境：
#   1. 建立临时目录
#   2. 建立 NEMO 开发数据库并写入示例数据
#   3. 放入一个测试用 SQLite 数据库（demo.db，自动挂载为 demo schema）
#   4. 把项目的 web/ 模板与 assets 复制到临时目录，用 --dev 启动
#   5. 服务退出后，把临时 web/ 的改动同步回项目 web/
#
# 可选环境变量：
#   NEMO_BIN        nemo 可执行文件（默认 PATH，其次 D:\Programs\GNU\bin\nemo.exe）
#   SQLITE_BIN      sqlite3 可执行文件（默认 PATH，其次 D:\Programs\GNU\bin\sqlite3.exe）
#   NEMO_TMP_ROOT   临时根目录（默认 /d/Temp，即 D:\Temp）
#   NEMO_WEB_BIND   监听地址（默认 127.0.0.1）
#   NEMO_WEB_PORT   监听端口（默认 8888）

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Git Bash / MSYS 下把 POSIX 路径转成 Windows 原生程序可接受的路径。
winpath() {
	if command -v cygpath >/dev/null 2>&1; then
		cygpath -w "$1"
	else
		printf '%s' "$1"
	fi
}

TMP_ROOT="${NEMO_TMP_ROOT:-/d/Temp}"
if [ ! -d "$TMP_ROOT" ]; then
	if [ -d "D:/Temp" ]; then
		TMP_ROOT="D:/Temp"
	else
		mkdir -p "$TMP_ROOT"
	fi
fi
WORK="$TMP_ROOT/nemo-dev-web"
WEB_TMP="$WORK/web"
DB_DIR="$WORK/db"

if [ -z "${NEMO_BIN:-}" ]; then
	if command -v nemo >/dev/null 2>&1; then
		NEMO_BIN="$(command -v nemo)"
	elif [ -x "/d/Programs/GNU/bin/nemo.exe" ]; then
		NEMO_BIN="/d/Programs/GNU/bin/nemo.exe"
	else
		echo "找不到 nemo，可用 NEMO_BIN=/path/to/nemo 指定" >&2
		exit 1
	fi
fi
if [ -z "${SQLITE_BIN:-}" ]; then
	if command -v sqlite3 >/dev/null 2>&1; then
		SQLITE_BIN="$(command -v sqlite3)"
	elif [ -x "/d/Programs/GNU/bin/sqlite3.exe" ]; then
		SQLITE_BIN="/d/Programs/GNU/bin/sqlite3.exe"
	else
		echo "找不到 sqlite3，可用 SQLITE_BIN=/path/to/sqlite3 指定" >&2
		exit 1
	fi
fi

# 1. 建立临时目录（每次从干净环境开始）
rm -rf "$WORK"
mkdir -p "$DB_DIR" "$WEB_TMP"

# 2. 建立开发数据库与示例数据
NEMO_DB="$(winpath "$DB_DIR")"
"$NEMO_BIN" --create "$NEMO_DB" < /dev/null >/dev/null
"$NEMO_BIN" -c "CREATE TABLE users (id INTEGER PRIMARY KEY, name VARCHAR(64), email VARCHAR(128)); INSERT INTO users (id, name, email) VALUES (1, 'alice', 'alice@example.com'), (2, 'bob', 'bob@example.com'); CREATE TABLE notes (id INTEGER PRIMARY KEY, body VARCHAR(1024)); INSERT INTO notes (id, body) VALUES (1, 'hello nemo');" "$NEMO_DB"

# 3. 测试用 SQLite 数据库：*.db 会被挂载为同名只读 schema
SQLITE_DB="$DB_DIR/demo.db"
"$SQLITE_BIN" "$(winpath "$SQLITE_DB")" <<'SQL'
CREATE TABLE widgets (id INTEGER PRIMARY KEY, name TEXT, price REAL);
INSERT INTO widgets (name, price) VALUES ('alpha', 12.5), ('beta', 3.25);
CREATE TABLE orders (id INTEGER PRIMARY KEY, widget_id INTEGER, qty INTEGER);
INSERT INTO orders (widget_id, qty) VALUES (1, 2), (2, 5);
SQL

# 4. 复制项目 web 目录到临时目录
cp -R "$ROOT/web/." "$WEB_TMP/"

# 5. 服务结束后把临时 web/ 同步回项目（正常退出与 Ctrl+C 都执行）
sync_back() {
	trap - EXIT INT TERM
	echo
	echo "[dev-web] 同步临时 web/ 回 $ROOT/web"
	if command -v rsync >/dev/null 2>&1; then
		rsync -a --delete "$WEB_TMP/" "$ROOT/web/"
	else
		cp -R "$WEB_TMP/." "$ROOT/web/"
	fi
}
trap sync_back EXIT INT TERM

PORT="${NEMO_WEB_PORT:-8888}"
BIND="${NEMO_WEB_BIND:-127.0.0.1}"
echo "[dev-web] temp:   $WORK"
echo "[dev-web] db:     $DB_DIR"
echo "[dev-web] sqlite: demo.db (schema: demo)"
echo "[dev-web] web:    $ROOT/web -> $WEB_TMP"
echo "[dev-web] URL:    http://$BIND:$PORT/"

"$NEMO_BIN" web "$NEMO_DB" --bind "$BIND" --port "$PORT" --dev "$(winpath "$WEB_TMP")"
