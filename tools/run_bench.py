"""Run the fixed C++/Go compatibility benchmark and print median timings."""

import os
import re
import statistics
import subprocess
import sys
import tempfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CPP_HELPER = os.environ.get(
    "NEMO_CPP_HELPER", os.path.join(ROOT, "tools", "cpp", "nemo_golden.exe")
)
GO_HELPER = os.path.join(ROOT, "tools", "go", "nemo_golden.exe")
ROWS = int(os.environ.get("NEMO_BENCH_ROWS", "100"))
REPEATS = int(os.environ.get("NEMO_BENCH_REPEATS", "3"))
KEYS = ("insert_ms", "checkpoint_ms", "aggregate_ms", "scan_ms")


def ensure_go_helper():
    if not os.path.exists(GO_HELPER):
        subprocess.run(["go", "build", "-o", GO_HELPER, "./tools/go"], cwd=ROOT, check=True)


def sample(helper):
    with tempfile.TemporaryDirectory(prefix="nemo-bench-") as tmp:
        out = subprocess.run(
            [helper, "bench", tmp, str(ROWS)], capture_output=True, text=True, check=True
        ).stdout
    values = {}
    for line in out.splitlines():
        if "=" in line:
            key, value = line.split("=", 1)
            try:
                values[key] = float(value)
            except ValueError:
                pass
    missing = [k for k in KEYS if k not in values]
    if missing:
        raise RuntimeError(f"{helper} did not report {missing}: {out!r}")
    return values


def main():
    if not os.path.exists(CPP_HELPER):
        print(f"C++ helper not found: {CPP_HELPER}", file=sys.stderr)
        return 2
    ensure_go_helper()

    results = {}
    for label, helper in (("C++", CPP_HELPER), ("Go", GO_HELPER)):
        samples = [sample(helper) for _ in range(REPEATS)]
        results[label] = {k: statistics.median(s[k] for s in samples) for k in KEYS}

    print(f"rows={ROWS} repeats={REPEATS}")
    print("| 阶段 | C++ (ms) | Go (ms) | Go / C++ |")
    print("|---|---:|---:|---:|")
    for key in KEYS:
        cpp = results["C++"][key]
        go = results["Go"][key]
        ratio = "n/a" if cpp == 0 else f"{go / cpp:.2f}x"
        print(f"| {key} | {cpp:.3f} | {go:.3f} | {ratio} |")
    return 0


if __name__ == "__main__":
    sys.exit(main())
