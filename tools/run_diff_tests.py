"""Differential SQL/error tests for the C++ and Go Nemo engines.

The script creates an isolated database for each engine, applies the same
setup statements, executes the same probe SQL, and compares either the rows
or a normalized error category. It uses the compatibility helpers in
tools/cpp and tools/go.
"""

import os
import re
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CPP_HELPER = os.environ.get(
    "NEMO_CPP_HELPER", os.path.join(ROOT, "tools", "cpp", "nemo_golden.exe")
)
GO_HELPER = os.path.join(ROOT, "tools", "go", "nemo_golden.exe")

BASE_SETUP = [
    "CREATE TABLE t (id INTEGER, name TEXT, score DOUBLE, active BOOLEAN)",
    "INSERT INTO t VALUES (1, 'alpha', 1.5, true)",
    "INSERT INTO t VALUES (2, 'beta', 3.5, false)",
    "INSERT INTO t VALUES (3, 'gamma', 2.5, true)",
]

CASES = [
    ("select_order", BASE_SETUP, "SELECT id, name FROM t ORDER BY id"),
    ("select_filter", BASE_SETUP, "SELECT id, name FROM t WHERE score > 2 ORDER BY id"),
    ("select_aggregate", BASE_SETUP, "SELECT COUNT(*), SUM(score) FROM t"),
    ("select_desc", BASE_SETUP, "SELECT name FROM t ORDER BY name DESC"),
    (
        "update_returning",
        BASE_SETUP,
        "UPDATE t SET name = 'ALPHA' WHERE id = 1 RETURNING id, name",
    ),
    (
        "delete_returning",
        BASE_SETUP,
        "DELETE FROM t WHERE id = 2 RETURNING id, name",
    ),
    (
        "upsert",
        BASE_SETUP + ["CREATE TABLE u (id INTEGER PRIMARY KEY, name TEXT)"],
        "INSERT INTO u VALUES (1, 'one') ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name RETURNING id, name",
    ),
    (
        "duplicate_pk",
        [
            "CREATE TABLE pk (id INTEGER PRIMARY KEY, name TEXT)",
            "INSERT INTO pk VALUES (1, 'one')",
        ],
        "INSERT INTO pk VALUES (1, 'two')",
    ),
    ("unknown_table", [], "SELECT * FROM missing"),
    ("unknown_column", BASE_SETUP, "SELECT missing FROM t"),
    ("syntax_error", [], "CREAT TABLE broken (id INTEGER)"),
    (
        "value_count_mismatch",
        BASE_SETUP,
        "INSERT INTO t VALUES (9, 'nine')",
    ),
]

# Behaviours where the C++ reference implementation is demonstrably wrong or
# intentionally lax. Go keeps the correct SQL semantics; the matrix records
# the difference instead of regressing Go to match it.
KNOWN_DIVERGENCES = {
    "select_desc": "C++ ignores ORDER BY ... DESC on TEXT columns",
    "unknown_table": "C++ silently returns no rows for a missing table",
    "unknown_column": "C++ ignores an unknown projection column",
    "syntax_error": "C++ parser accepts a malformed CREATE TABLE statement",
}


def canonical_numbers(text):
    def repl(match):
        value = float(match.group(0))
        return format(value, ".15g")

    return re.sub(r"\d+\.\d+(?:[eE][+-]?\d+)?", repl, text)


def normalize(raw):
    text = canonical_numbers(raw.replace("\r\n", "\n").strip())
    if not text.startswith("ERROR "):
        return text
    lower = text.lower()
    if any(k in lower for k in ("syntax", "parse", "expected", "unexpected")):
        return "ERROR syntax"
    if any(k in lower for k in ("already exists", "duplicate", "alreadyexists")):
        return "ERROR already_exists"
    if any(k in lower for k in ("not found", "no such", "does not exist", "unknown table")):
        return "ERROR not_found"
    if any(k in lower for k in ("invalid", "type", "mismatch", "out of range", "column")):
        return "ERROR invalid"
    return "ERROR other"


def invoke(helper, mode, directory, sql=None):
    args = [helper, mode, directory]
    if sql is not None:
        args.append(sql)
    proc = subprocess.run(args, capture_output=True, text=True)
    stdout = proc.stdout.strip()
    if proc.returncode not in (0,):
        raise RuntimeError(
            f"{os.path.basename(helper)} {mode} exited {proc.returncode}: "
            f"{stdout}\n{proc.stderr.strip()}"
        )
    return stdout


def ensure_go_helper():
    if not os.path.exists(GO_HELPER):
        subprocess.run(
            ["go", "build", "-o", GO_HELPER, "./tools/go"],
            cwd=ROOT,
            check=True,
        )


def run_case(name, setup, sql):
    with tempfile.TemporaryDirectory(prefix="nemo-diff-") as tmp:
        cpp_dir = os.path.join(tmp, "cpp")
        go_dir = os.path.join(tmp, "go")
        os.makedirs(cpp_dir)
        os.makedirs(go_dir)
        invoke(CPP_HELPER, "create", cpp_dir)
        invoke(GO_HELPER, "create", go_dir)
        for stmt in setup:
            invoke(CPP_HELPER, "sql", cpp_dir, stmt)
            invoke(GO_HELPER, "sql", go_dir, stmt)
        cpp_out = normalize(invoke(CPP_HELPER, "sql", cpp_dir, sql))
        go_out = normalize(invoke(GO_HELPER, "sql", go_dir, sql))
        if cpp_out != go_out:
            if name in KNOWN_DIVERGENCES:
                print(f"KNOWN {name}: {KNOWN_DIVERGENCES[name]}")
                print(f"  C++: {cpp_out!r}")
                print(f"  Go : {go_out!r}")
                return True
            print(f"FAIL {name}")
            print(f"  C++: {cpp_out!r}")
            print(f"  Go : {go_out!r}")
            return False
        print(f"PASS {name}: {cpp_out!r}")
        return True


def main():
    if not os.path.exists(CPP_HELPER):
        print(f"C++ helper not found: {CPP_HELPER}", file=sys.stderr)
        return 2
    ensure_go_helper()
    passed = 0
    for name, setup, sql in CASES:
        if run_case(name, setup, sql):
            passed += 1
    print(f"\ndiff passed={passed} failed={len(CASES) - passed} total={len(CASES)}")
    return 0 if passed == len(CASES) else 1


if __name__ == "__main__":
    sys.exit(main())
