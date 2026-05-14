#!/usr/bin/env python3
"""Cross-platform build helper for the hookhub Go service.

Thin wrapper around the `go` toolchain that exposes ergonomic subcommands
and works identically on Linux/macOS/Windows.

Examples
--------
    python scripts/build.py run                      # go run .
    python scripts/build.py run --                   # forward extra args to the binary
    python scripts/build.py dev                      # hot reload via `air` (auto-rebuilds on save)
    python scripts/build.py test                     # go test ./...
    python scripts/build.py test --run "Sign"        # filter by name pattern
    python scripts/build.py test --cover             # with coverage
    python scripts/build.py build                    # ALL platforms -> target/dist/<os>-<arch>/
                                                     #   + current-platform copy -> target/hookhub[.exe]
    python scripts/build.py build --current          # current platform only (faster iteration)
    python scripts/build.py build --debug            # keep debug info (no -s -w / -trimpath)
    python scripts/build.py dist                     # alias for `build` (cross-platform release)
    python scripts/build.py fmt                      # go fmt ./...
    python scripts/build.py vet                      # go vet ./...
    python scripts/build.py tidy                     # go mod tidy
    python scripts/build.py clean                    # remove target/
    python scripts/build.py all                      # clean -> tidy -> fmt -> vet -> test -> build
    python scripts/build.py --env-file .env run      # load env vars first

Notes
-----
* Pure stdlib, Python 3.8+; no third-party deps.
* Auto-discovers `go` from PATH or common install locations on Windows.
* `target/` is the canonical artifact directory and is wiped by `clean`.
* Exposes :func:`build_one` so scripts/deploy.py can reuse the exact same
  build flags (CGO_ENABLED=0 / -trimpath / -ldflags="-s -w") without
  duplicating the recipe.
"""
from __future__ import annotations

import argparse
import os
import platform
import shlex
import shutil
import signal
import subprocess
import sys
from pathlib import Path
from typing import Callable, Dict, List, Optional, Sequence

# scripts/build.py lives one level below the repo root. All commands run with
# cwd=ROOT so `go build .` keeps resolving the main package correctly.
ROOT = Path(__file__).resolve().parent.parent
TARGET_DIR = ROOT / "target"
DIST_DIR = TARGET_DIR / "dist"
IS_WINDOWS = platform.system() == "Windows"
BIN_NAME = "hookhub.exe" if IS_WINDOWS else "hookhub"

# (GOOS, GOARCH, exe_suffix)
DIST_TARGETS = [
    ("linux", "amd64", ""),
    ("linux", "arm64", ""),
    ("windows", "amd64", ".exe"),
    ("darwin", "amd64", ""),
    ("darwin", "arm64", ""),
]


def _current_target() -> tuple:
    """Resolve the host GOOS/GOARCH/exe_suffix triple.

    Used to copy the matching dist binary to target/ for convenient local runs.
    """
    sys_name = platform.system()
    goos = {"Linux": "linux", "Darwin": "darwin", "Windows": "windows"}.get(sys_name, "linux")
    machine = platform.machine().lower()
    if machine in ("x86_64", "amd64"):
        goarch = "amd64"
    elif machine in ("aarch64", "arm64"):
        goarch = "arm64"
    else:
        goarch = "amd64"
    suffix = ".exe" if goos == "windows" else ""
    return goos, goarch, suffix


# ----------------------------- pretty output -----------------------------

def _enable_windows_ansi() -> None:
    if not IS_WINDOWS:
        return
    try:
        import ctypes

        kernel32 = ctypes.windll.kernel32
        for handle_id in (-11, -12):
            handle = kernel32.GetStdHandle(handle_id)
            mode = ctypes.c_uint32()
            if kernel32.GetConsoleMode(handle, ctypes.byref(mode)):
                kernel32.SetConsoleMode(handle, mode.value | 0x0004)
    except Exception:
        pass


_USE_COLOR = sys.stdout.isatty() and os.environ.get("NO_COLOR") is None
_enable_windows_ansi()


def _paint(code: str, text: str) -> str:
    return f"\033[{code}m{text}\033[0m" if _USE_COLOR else text


def info(msg: str) -> None:
    print(_paint("36", f"[build] {msg}"), flush=True)


def warn(msg: str) -> None:
    print(_paint("33", f"[build] {msg}"), flush=True)


def error(msg: str) -> None:
    print(_paint("31", f"[build] {msg}"), file=sys.stderr, flush=True)


def _format_cmd(cmd: Sequence[str]) -> str:
    if IS_WINDOWS:
        return subprocess.list2cmdline(list(cmd))
    return " ".join(shlex.quote(c) for c in cmd)


# ----------------------------- go discovery -----------------------------

def find_go() -> Path:
    on_path = shutil.which("go")
    if on_path:
        return Path(on_path)

    # Respect $GOROOT if it points at a real install.
    goroot = os.environ.get("GOROOT")
    if goroot:
        candidate = Path(goroot) / "bin" / ("go.exe" if IS_WINDOWS else "go")
        if candidate.is_file():
            return candidate

    candidates: List[Path] = []
    if IS_WINDOWS:
        candidates.extend(
            Path(p)
            for p in [
                r"C:\Program Files\Go\bin\go.exe",
                r"C:\Go\bin\go.exe",
                r"D:\Program Files\Go\bin\go.exe",
                r"D:\Go\bin\go.exe",
                os.path.join(os.environ.get("LOCALAPPDATA", ""), "go", "bin", "go.exe"),
                os.path.join(os.environ.get("USERPROFILE", ""), "go", "bin", "go.exe"),
            ]
            if p
        )
    else:
        candidates.extend(
            Path(p)
            for p in [
                "/usr/local/go/bin/go",
                "/usr/lib/go/bin/go",
                "/opt/homebrew/bin/go",
                "/usr/bin/go",
                os.path.expanduser("~/go/bin/go"),
                os.path.expanduser("~/sdk/go/bin/go"),
            ]
        )

    for c in candidates:
        if c.is_file():
            return c

    raise FileNotFoundError(
        "Could not find `go`. Install Go from https://go.dev/dl/ "
        "and ensure it is on PATH (or add it manually to find_go() in build.py)."
    )


# ----------------------------- env file -----------------------------

def load_env_file(path: Path) -> Dict[str, str]:
    if not path.exists():
        raise FileNotFoundError(f"env file not found: {path}")
    env: Dict[str, str] = {}
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export "):].lstrip()
        if "=" not in line:
            warn(f"skip invalid env line: {raw}")
            continue
        key, value = line.split("=", 1)
        value = value.strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
            value = value[1:-1]
        env[key.strip()] = value
    return env


# ----------------------------- artifact handling -----------------------------

def clean_target() -> None:
    if TARGET_DIR.exists():
        shutil.rmtree(TARGET_DIR)
        info(f"removed {TARGET_DIR.relative_to(ROOT)}/")


def ensure_target() -> None:
    TARGET_DIR.mkdir(parents=True, exist_ok=True)


# ----------------------------- go invocation -----------------------------

def run_go(
    args: Sequence[str],
    *,
    env_overrides: Optional[Dict[str, str]] = None,
    extra_env: Optional[Dict[str, str]] = None,
) -> int:
    go = find_go()
    cmd: List[str] = [str(go), *args]
    env = os.environ.copy()
    if env_overrides:
        env.update(env_overrides)
    if extra_env:
        env.update(extra_env)

    info(f"$ {_format_cmd(cmd)}")
    if extra_env:
        kv = " ".join(f"{k}={v}" for k, v in extra_env.items())
        info(f"  (with {kv})")
    try:
        return subprocess.call(cmd, cwd=str(ROOT), env=env)
    except KeyboardInterrupt:
        warn("interrupted")
        return 130


# ----------------------------- public build API -----------------------------

def build_one(
    *,
    goos: str,
    goarch: str,
    out_path: Path,
    debug: bool = False,
    env_overrides: Optional[Dict[str, str]] = None,
) -> int:
    """Cross-compile a single static hookhub binary into ``out_path``.

    This is the single source of truth for our release-quality build flags:
    ``CGO_ENABLED=0`` + ``-trimpath`` + ``-ldflags="-s -w"`` (stripped) unless
    ``debug=True``. Both ``cmd_build`` here and ``scripts/deploy.py`` go
    through this function so the produced artifacts are byte-identical.
    """
    out_path.parent.mkdir(parents=True, exist_ok=True)

    build_args: List[str] = ["build"]
    if not debug:
        build_args.extend(["-trimpath", "-ldflags", "-s -w"])

    extra_env: Dict[str, str] = {
        "CGO_ENABLED": "0",
        "GOOS": goos,
        "GOARCH": goarch,
    }
    return run_go(
        [*build_args, "-o", str(out_path), "."],
        env_overrides=env_overrides,
        extra_env=extra_env,
    )


# ----------------------------- subcommand handlers -----------------------------

def cmd_run(ns: argparse.Namespace) -> int:
    args: List[str] = ["run", "."]
    if ns.passthrough:
        args.append("--")
        args.extend(ns.passthrough)
    return run_go(args, env_overrides=ns.env)


def _find_air() -> Optional[Path]:
    """Locate the `air` binary on PATH or in $GOBIN / $GOPATH/bin."""
    on_path = shutil.which("air")
    if on_path:
        return Path(on_path)
    candidates: List[Path] = []
    gobin = os.environ.get("GOBIN")
    if gobin:
        candidates.append(Path(gobin) / ("air.exe" if IS_WINDOWS else "air"))
    gopath = os.environ.get("GOPATH") or os.path.expanduser("~/go")
    candidates.append(Path(gopath) / "bin" / ("air.exe" if IS_WINDOWS else "air"))
    for c in candidates:
        if c.is_file():
            return c
    return None


def cmd_dev(ns: argparse.Namespace) -> int:
    """Run the server with hot reload via `air` (re-build on .go save)."""
    air = _find_air()
    if air is None:
        error(
            "`air` not found. Install it once with:\n"
            "    go install github.com/air-verse/air@latest\n"
            "Then make sure $(go env GOPATH)/bin is on PATH (or set $GOBIN)."
        )
        return 2

    env = os.environ.copy()
    if ns.env:
        env.update(ns.env)

    cmd: List[str] = [str(air)]
    if ns.passthrough:
        cmd.append("--")
        cmd.extend(ns.passthrough)

    info(f"$ {_format_cmd(cmd)}")
    if ns.env:
        info(f"  (loaded {len(ns.env)} env vars from --env-file)")

    # Use Popen + signal forwarding so SIGINT/SIGTERM to this Python wrapper
    # propagates to air (which in turn kills the rebuilt hookhub child). Without
    # this, an external `kill -TERM <pid>` only kills the wrapper and orphans
    # both air and the dev binary.
    proc = subprocess.Popen(cmd, cwd=str(ROOT), env=env)

    def _forward(signum: int, _frame) -> None:
        try:
            proc.send_signal(signum)
        except ProcessLookupError:
            pass

    previous: Dict[int, object] = {}
    for sig in (signal.SIGINT, signal.SIGTERM):
        previous[sig] = signal.signal(sig, _forward)
    try:
        return proc.wait()
    finally:
        for sig, handler in previous.items():
            try:
                signal.signal(sig, handler)  # type: ignore[arg-type]
            except (TypeError, ValueError):
                pass
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()


def cmd_test(ns: argparse.Namespace) -> int:
    # 这些属性只在 `test` 子命令的 parser 里定义。`cmd_all` 串行调用时传过来
    # 的是 `all` 子命令的 Namespace，缺这些字段，所以用 getattr 兜底。
    args: List[str] = ["test", "./..."]
    if getattr(ns, "verbose", False):
        args.append("-v")
    if getattr(ns, "cover", False):
        args.append("-cover")
    run_pattern = getattr(ns, "run", None)
    if run_pattern:
        args.extend(["-run", run_pattern])
    args.extend(getattr(ns, "go", []) or [])
    return run_go(args, env_overrides=ns.env)


def cmd_build(ns: argparse.Namespace) -> int:
    """Build static, dependency-free binaries.

    Default: cross-compile for every entry in DIST_TARGETS, then drop a copy
    of the current-platform binary at target/hookhub[.exe] so the user can run
    it directly without diving into target/dist/...

    Flags:
        --current  only build for the host platform (faster local iteration)
        --debug    skip -trimpath / -ldflags="-s -w" so the binary keeps debug
                   info (larger, useful for delve / pprof line numbers)
    """
    ensure_target()
    only_current: bool = bool(getattr(ns, "current", False))
    debug: bool = bool(getattr(ns, "debug", False))

    host = _current_target()
    targets = [host] if only_current else list(DIST_TARGETS)

    if not only_current:
        if DIST_DIR.exists():
            shutil.rmtree(DIST_DIR)
        DIST_DIR.mkdir(parents=True, exist_ok=True)

    overall_rc = 0
    for goos, goarch, suffix in targets:
        if only_current:
            out_path = TARGET_DIR / BIN_NAME
        else:
            out_dir = DIST_DIR / f"{goos}-{goarch}"
            out_dir.mkdir(parents=True, exist_ok=True)
            out_path = out_dir / f"hookhub{suffix}"

        info(f"==> build {goos}/{goarch}{' (debug)' if debug else ''}")
        rc = build_one(
            goos=goos,
            goarch=goarch,
            out_path=out_path,
            debug=debug,
            env_overrides=ns.env,
        )
        if rc != 0:
            error(f"build failed for {goos}/{goarch}: rc={rc}")
            overall_rc = rc
            continue
        size_kb = out_path.stat().st_size // 1024
        info(f"target <- binary: {out_path.relative_to(ROOT)} ({size_kb} KB)")

    # Convenience: drop the host-matching binary at target/ root so the user
    # can run `./target/hookhub` without remembering the os/arch directory.
    if not only_current and overall_rc == 0:
        host_os, host_arch, host_suffix = host
        src = DIST_DIR / f"{host_os}-{host_arch}" / f"hookhub{host_suffix}"
        if src.is_file():
            dst = TARGET_DIR / BIN_NAME
            shutil.copy2(src, dst)
            try:
                dst.chmod(0o755)
            except OSError:
                pass
            info(f"copied current-platform binary -> {dst.relative_to(ROOT)}")
    return overall_rc


def cmd_dist(ns: argparse.Namespace) -> int:
    """Alias for `build` (kept for backwards compatibility)."""
    return cmd_build(ns)


def cmd_fmt(ns: argparse.Namespace) -> int:
    return run_go(["fmt", "./..."], env_overrides=ns.env)


def cmd_vet(ns: argparse.Namespace) -> int:
    return run_go(["vet", "./..."], env_overrides=ns.env)


def cmd_tidy(ns: argparse.Namespace) -> int:
    return run_go(["mod", "tidy"], env_overrides=ns.env)


def cmd_clean(ns: argparse.Namespace) -> int:  # noqa: ARG001 - ns kept for uniform signature
    clean_target()
    info("go clean -cache (skipped; use `go clean -cache` manually if needed)")
    return 0


def cmd_all(ns: argparse.Namespace) -> int:
    pipeline: List[tuple] = [
        ("clean", cmd_clean),
        ("tidy", cmd_tidy),
        ("fmt", cmd_fmt),
        ("vet", cmd_vet),
        ("test", cmd_test),
        ("build", cmd_build),
    ]
    for label, fn in pipeline:
        info(f"==> {label}")
        rc = fn(ns)
        if rc != 0:
            error(f"{label} failed with exit code {rc}")
            return rc
    info("all done.")
    return 0


# ----------------------------- argparse wiring -----------------------------

def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="scripts/build.py",
        description="Cross-platform build helper for the hookhub Go service.",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument(
        "--env-file",
        type=Path,
        metavar="PATH",
        help="Load env vars from a dotenv-style file before running `go`.",
    )

    sub = parser.add_subparsers(dest="cmd", required=True, metavar="<command>")

    p_run = sub.add_parser("run", help="Run the server (go run .)")
    p_run.add_argument(
        "passthrough", nargs=argparse.REMAINDER,
        help="Args after `--` are forwarded to the binary, e.g. -- -env-file .env",
    )
    p_run.set_defaults(func=cmd_run)

    p_dev = sub.add_parser(
        "dev",
        help="Hot-reload dev server via `air` (rebuilds on .go save).",
    )
    p_dev.add_argument(
        "passthrough", nargs=argparse.REMAINDER,
        help="Args after `--` are forwarded to `air` itself, not to the binary.",
    )
    p_dev.set_defaults(func=cmd_dev)

    p_test = sub.add_parser("test", help="Run unit tests (go test ./...)")
    p_test.add_argument("--run", metavar="REGEX", help="Forwarded as `go test -run REGEX`")
    p_test.add_argument("--verbose", "-v", action="store_true", help="Forwarded as -v")
    p_test.add_argument("--cover", action="store_true", help="Forwarded as -cover")
    p_test.add_argument(
        "--go",
        action="append",
        default=[],
        metavar="ARG",
        help="Extra raw arg for `go test` (repeatable).",
    )
    p_test.set_defaults(func=cmd_test)

    p_build = sub.add_parser(
        "build",
        help="Build static binaries for ALL platforms (-> target/dist/<os>-<arch>/) "
             "and copy the host-matching one to target/hookhub[.exe].",
    )
    p_build.add_argument(
        "--current",
        action="store_true",
        help="Only build for the current host platform (faster iteration).",
    )
    p_build.add_argument(
        "--debug",
        action="store_true",
        help="Keep debug info (skip -trimpath -ldflags=\"-s -w\").",
    )
    p_build.set_defaults(func=cmd_build)

    p_dist = sub.add_parser(
        "dist",
        help="Alias for `build` — cross-platform static release binaries.",
    )
    p_dist.set_defaults(func=cmd_dist)
    sub.add_parser("fmt", help="go fmt ./...").set_defaults(func=cmd_fmt)
    sub.add_parser("vet", help="go vet ./...").set_defaults(func=cmd_vet)
    sub.add_parser("tidy", help="go mod tidy").set_defaults(func=cmd_tidy)
    sub.add_parser("clean", help="Remove target/").set_defaults(func=cmd_clean)
    sub.add_parser("all", help="clean -> tidy -> fmt -> vet -> test -> build").set_defaults(func=cmd_all)

    return parser


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_parser()
    ns = parser.parse_args(argv)

    overrides: Dict[str, str] = {}
    if ns.env_file:
        try:
            overrides = load_env_file(ns.env_file)
            info(f"loaded {len(overrides)} vars from {ns.env_file}")
        except FileNotFoundError as exc:
            error(str(exc))
            return 2
    ns.env = overrides

    func: Callable[[argparse.Namespace], int] = ns.func
    try:
        return func(ns)
    except FileNotFoundError as exc:
        error(str(exc))
        return 2


if __name__ == "__main__":
    sys.exit(main())
