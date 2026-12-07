#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build the native library if needed and run tests/python in isolation."""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
LIB = ROOT / "python" / "nemo" / (
    "_nemo_native.dll" if sys.platform == "win32" else "_nemo_native.so"
)


def main() -> int:
    if not LIB.exists():
        subprocess.run(
            [sys.executable, str(ROOT / "tools" / "build_python.py")],
            cwd=ROOT,
            check=True,
        )
    env = dict(os.environ)
    env["PYTHONPATH"] = str(ROOT / "python") + os.pathsep + env.get("PYTHONPATH", "")
    return subprocess.call(
        [sys.executable, "-m", "unittest", "discover", "-s", "tests/python", "-v"],
        cwd=ROOT,
        env=env,
    )


if __name__ == "__main__":
    raise SystemExit(main())
