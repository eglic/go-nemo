"""Minimal test runner for the upstream py-nemo suite.

The environment has no pytest distribution available, so this runner provides
the small subset of pytest behaviour the suite uses (raises/skip/main) and
discovers plain functions plus Test* classes.
"""

import contextlib
import importlib.util
import inspect
import os
import re
import shutil
import sys
import tempfile
import traceback
import types

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, os.path.join(ROOT, "python"))


class _Raises:
    def __init__(self, expected, match=None):
        self.expected = expected
        self.match = match
        self.value = None

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        if exc_type is None:
            raise AssertionError(f"DID NOT RAISE {self.expected}")
        if not issubclass(exc_type, self.expected):
            return False
        self.value = exc
        if self.match and not re.search(self.match, str(exc)):
            raise AssertionError(f"exception {exc!r} does not match {self.match!r}")
        return True


class _Skip(Exception):
    pass


_pytest = types.ModuleType("pytest")
_pytest.raises = _Raises
_pytest.skip = lambda reason="", allow_module_level=False: (_ for _ in ()).throw(_Skip(reason))
_pytest.main = lambda args=None, **kwargs: 0
sys.modules.setdefault("pytest", _pytest)


def discover(path):
    spec = importlib.util.spec_from_file_location("case_" + os.path.basename(path)[:-3], path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    cases = []
    for name, obj in vars(module).items():
        if name.startswith("test_") and inspect.isfunction(obj):
            cases.append((name, obj, None))
        elif name.startswith("Test") and inspect.isclass(obj):
            instance = obj()
            if hasattr(instance, "setup_class"):
                instance.setup_class()
            for meth in dir(instance):
                if meth.startswith("test_"):
                    cases.append((f"{name}.{meth}", getattr(instance, meth), instance))
    return cases


def main(argv):
    files = argv or sorted(
        os.path.join(ROOT, "tests", "python", f)
        for f in os.listdir(os.path.join(ROOT, "tests", "python"))
        if f.startswith("test_") and f.endswith(".py")
    )
    files = [os.path.abspath(p) for p in files]
    passed, failed, skipped = 0, 0, 0
    failures = []
    for path in files:
        # Several test modules capture pathlib.Path.cwd() at import time.
        # Keep discovery and execution in the same temporary working directory
        # so Python's view of .nemo/<name> matches the engine's view.
        cwd = os.getcwd()
        run_dir = tempfile.mkdtemp(prefix="nss-nemo-test-")
        try:
            os.chdir(run_dir)
            try:
                cases = discover(path)
            except _Skip as e:
                print(f"SKIP {os.path.basename(path)}: {e}")
                skipped += 1
                continue
            except Exception as e:
                print(f"LOAD FAIL {os.path.basename(path)}: {e}")
                failed += 1
                failures.append((os.path.basename(path), str(e)))
                continue
            for name, fn, instance in cases:
                try:
                    if instance is not None:
                        if hasattr(instance, "_testMethodName"):
                            instance._testMethodName = fn.__name__
                        for hook in ("setup_method", "setUp"):
                            if hasattr(instance, hook):
                                method = getattr(instance, hook)
                                try:
                                    inspect.signature(method).bind(fn.__name__)
                                except TypeError:
                                    method()
                                else:
                                    method(fn.__name__)
                    fn()
                    passed += 1
                except _Skip:
                    skipped += 1
                except SystemExit as e:
                    if e.code not in (None, 0):
                        failed += 1
                        failures.append((name, f"SystemExit: {e.code}"))
                except BaseException as e:
                    failed += 1
                    failures.append((name, f"{type(e).__name__}: {e}"))
                    if os.environ.get("NEMO_TEST_VERBOSE"):
                        traceback.print_exc()
                    else:
                        tb = traceback.format_exc().strip().splitlines()
                        print(f"FAIL {name}: {tb[-1]}")
                finally:
                    if instance is not None:
                        for hook in ("teardown_method", "tearDown"):
                            if not hasattr(instance, hook):
                                continue
                            try:
                                method = getattr(instance, hook)
                                try:
                                    inspect.signature(method).bind(fn.__name__)
                                except TypeError:
                                    method()
                                else:
                                    method(fn.__name__)
                            except BaseException:
                                pass
        finally:
            os.chdir(cwd)
    print(f"\npassed={passed} failed={failed} skipped={skipped}")
    for name, msg in failures[:40]:
        print(f"  - {name}: {msg}")
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
