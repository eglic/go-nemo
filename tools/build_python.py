#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build the Go c-shared library used by python/nemo."""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
NAME = "_nemo_native.dll" if sys.platform == "win32" else "_nemo_native.so"
OUT = ROOT / "python" / "nemo" / NAME


def main() -> int:
    OUT.parent.mkdir(parents=True, exist_ok=True)
    cmd = [
        "go",
        "build",
        "-buildmode=c-shared",
        "-o",
        str(OUT),
        "./bindings/go",
    ]
    subprocess.run(cmd, cwd=ROOT, check=True)
    print(OUT)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
