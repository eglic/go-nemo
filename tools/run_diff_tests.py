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
    (
        "null_predicate",
        BASE_SETUP + ["INSERT INTO t VALUES (4, NULL, NULL, NULL)"],
        "SELECT id, name FROM t WHERE score IS NULL ORDER BY id",
    ),
    ("boolean_filter", BASE_SETUP, "SELECT id FROM t WHERE active = true ORDER BY id"),
    ("in_list", BASE_SETUP, "SELECT id FROM t WHERE id IN (1, 3) ORDER BY id"),
    ("between", BASE_SETUP, "SELECT id FROM t WHERE id BETWEEN 1 AND 2 ORDER BY id"),
    ("min_max", BASE_SETUP, "SELECT MIN(score), MAX(score) FROM t"),
    ("distinct", BASE_SETUP, "SELECT DISTINCT active FROM t"),
    (
        "coalesce",
        BASE_SETUP + ["INSERT INTO t VALUES (4, 'delta', NULL, true)"],
        "SELECT id, COALESCE(score, 0) FROM t ORDER BY id",
    ),
    ("case_expression", BASE_SETUP, "SELECT CASE WHEN score > 2 THEN 'high' ELSE 'low' END FROM t ORDER BY id"),
    ("like_prefix", BASE_SETUP, "SELECT name FROM t WHERE name LIKE 'a%' ORDER BY name"),
    ("like_middle", BASE_SETUP, "SELECT name FROM t WHERE name LIKE '%e%' ORDER BY name"),
    ("like_single", BASE_SETUP, "SELECT name FROM t WHERE name LIKE 'a_pha'"),
    (
        "multi_row_insert",
        ["CREATE TABLE m (id INTEGER, name TEXT)", "INSERT INTO m VALUES (1, 'a'), (2, 'b')"],
        "SELECT id, name FROM m ORDER BY id",
    ),
    (
        "value_type_mismatch",
        BASE_SETUP,
        "INSERT INTO t VALUES ('x', 'n', 1.0, true)",
    ),
    (
        "arithmetic_projection",
        BASE_SETUP,
        "SELECT id, score * 2 FROM t ORDER BY id",
    ),
    ("count_where", BASE_SETUP, "SELECT COUNT(*) FROM t WHERE active = true"),
    (
        "cast_function",
        BASE_SETUP,
        "SELECT CAST(id AS DOUBLE) FROM t ORDER BY id",
    ),
    ("group_by_order", BASE_SETUP, "SELECT active, COUNT(*) FROM t GROUP BY active ORDER BY active"),
    ("duplicate_table", BASE_SETUP, "CREATE TABLE t (id INTEGER)"),
    ("where_unknown_column", BASE_SETUP, "SELECT id FROM t WHERE missing = 1"),
    ("delete_missing_table", BASE_SETUP, "DELETE FROM missing"),
]

# Behaviours where the C++ reference implementation is demonstrably wrong or
# intentionally lax. Go keeps the correct SQL semantics; the matrix records
# the difference instead of regressing Go to match it.
KNOWN_HITS = set()

KNOWN_DIVERGENCES = {
    "select_desc": "C++ ignores ORDER BY ... DESC on TEXT columns",
    "unknown_table": "C++ silently returns no rows for a missing table",
    "unknown_column": "C++ ignores an unknown projection column",
    "syntax_error": "C++ parser accepts a malformed CREATE TABLE statement",
    "arithmetic_projection": "C++ echoes arithmetic projection expressions instead of evaluating them",
    "count_where": "C++ ignores WHERE when evaluating COUNT(*)",
    "cast_function": "C++ parser truncates CAST(...) at the first whitespace",
    "group_by_order": "C++ does not apply ORDER BY to grouped BOOLEAN output",
    "duplicate_table": "C++ accepts a duplicate CREATE TABLE as a no-op",
    "where_unknown_column": "C++ silently returns no rows for an unknown WHERE column",
    "delete_missing_table": "C++ accepts DELETE FROM a missing table as a no-op",
    "multi_row_insert": "C++ multi-row VALUES only inserts the first row",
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
    # strconv.ParseInt reports a bad value as "invalid syntax"; that is a type
    # conversion failure, not a SQL syntax error.
    if "invalid syntax" in lower and any(k in lower for k in ("strconv", "parsing", "parseint", "parsefloat")):
        return "ERROR invalid"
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
                KNOWN_HITS.add(name)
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
    print(
        f"\ndiff passed={passed} failed={len(CASES) - passed} "
        f"known={len(KNOWN_HITS)} total={len(CASES)}"
    )
    return 0 if passed == len(CASES) else 1


if __name__ == "__main__":
    sys.exit(main())
