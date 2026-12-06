"""Compare C++ and Go scan/aggregate speed on the same read-only .nm file.

The dataset is generated once by the Go helper inside a single transaction so
insert/commit cost is excluded from the numbers. Both engines then open that
same file and execute identical queries, which also verifies that the Go-built
file is readable by C++.
"""

import math
import os
import statistics
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CPP_HELPER = os.environ.get(
    "NEMO_CPP_HELPER", os.path.join(ROOT, "tools", "cpp", "nemo_golden.exe")
)
GO_HELPER = os.path.join(ROOT, "tools", "go", "nemo_golden.exe")
ROWS = int(os.environ.get("NEMO_READONLY_ROWS", "10000"))
REPEATS = int(os.environ.get("NEMO_READONLY_REPEATS", "3"))


def ensure_go_helper():
    if not os.path.exists(GO_HELPER):
        subprocess.run(["go", "build", "-o", GO_HELPER, "./tools/go"], cwd=ROOT, check=True)


def parse(out):
    values = {}
    for line in out.splitlines():
        if "=" in line:
            key, value = line.split("=", 1)
            try:
                values[key] = float(value)
            except ValueError:
                values[key] = value
    required = ("aggregate_ms", "scan_ms", "scanned", "sum")
    missing = [key for key in required if key not in values]
    if missing:
        raise RuntimeError(f"helper did not report {missing}: {out!r}")
    return values


def sample(helper, directory):
    out = subprocess.run(
        [helper, "bench_read", directory], capture_output=True, text=True, check=True
    ).stdout
    return parse(out)


def main():
    if not os.path.exists(CPP_HELPER):
        print(f"C++ helper not found: {CPP_HELPER}", file=sys.stderr)
        return 2
    ensure_go_helper()

    with tempfile.TemporaryDirectory(prefix="nemo-readonly-") as tmp:
        created = subprocess.run(
            [GO_HELPER, "bench_create", tmp, str(ROWS)],
            capture_output=True,
            text=True,
            check=True,
        ).stdout
        created_values = {}
        for line in created.splitlines():
            if "=" in line:
                key, value = line.split("=", 1)
                try:
                    created_values[key] = float(value)
                except ValueError:
                    pass

        results = {}
        for label, helper in (("C++", CPP_HELPER), ("Go", GO_HELPER)):
            samples = [sample(helper, tmp) for _ in range(REPEATS)]
            results[label] = {
                "aggregate_ms": statistics.median(s["aggregate_ms"] for s in samples),
                "scan_ms": statistics.median(s["scan_ms"] for s in samples),
                "rows": int(samples[0]["scanned"]),
                "sum": float(samples[0]["sum"]),
            }

    cpp, go = results["C++"], results["Go"]
    if cpp["rows"] != ROWS or go["rows"] != ROWS:
        print(f"row count mismatch: C++={cpp['rows']} Go={go['rows']} want={ROWS}", file=sys.stderr)
        return 1
    if not math.isclose(cpp["sum"], go["sum"], rel_tol=1e-12, abs_tol=1e-6):
        print(f"sum mismatch: C++={cpp['sum']} Go={go['sum']}", file=sys.stderr)
        return 1

    print(f"rows={ROWS} repeats={REPEATS}")
    print(f"dataset_create_ms={created_values['create_ms']:.3f} checkpoint_ms={created_values['checkpoint_ms']:.3f}")
    print("| 阶段 | C++ (ms) | Go (ms) | Go / C++ |")
    print("|---|---:|---:|---:|")
    for key in ("aggregate_ms", "scan_ms"):
        ratio = "n/a" if cpp[key] == 0 else f"{go[key] / cpp[key]:.2f}x"
        print(f"| {key} | {cpp[key]:.3f} | {go[key]:.3f} | {ratio} |")
    print(f"verified rows={cpp['rows']} sum={cpp['sum']:.6f}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
