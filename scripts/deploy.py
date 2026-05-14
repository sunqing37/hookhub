#!/usr/bin/env python3
"""hookhub 远程部署助手（Python 版）。

首次使用：
  1) cp scripts/deploy.conf.example scripts/deploy.conf
  2) 编辑 scripts/deploy.conf，至少填好 DEPLOY_SSH_HOST / DEPLOY_SSH_USER
  3) cp .env.example .env.production && 改成生产配置
  4) python scripts/deploy.py init      # 在远端建用户/目录/systemd/上传 .env
  5) python scripts/deploy.py deploy    # 构建并推送二进制 + 启动服务

可选：在 init 之前预先核对 host key 指纹（防 MITM）：
  python scripts/deploy.py trust-host          # 接受新主机并打印指纹
  python scripts/deploy.py trust-host --force  # 服务器换机/换密钥时刷新

日常迭代：
  python scripts/deploy.py deploy        # test -> build -> 上传 -> restart

远端要求：
  - 任意带 systemd 的 Linux
  - DEPLOY_SSH_USER 拥有免密 sudo（推荐 NOPASSWD）

本地要求：
  - Python 3.8+
  - go（交叉编译用）
  - ssh / scp（Windows 10+ 自带 OpenSSH 即可）

ssh 行为说明：
  脚本对所有 ssh/scp 调用都带 `StrictHostKeyChecking=accept-new`，第一次连
  陌生主机会自动接受 host key 并写入 ~/.ssh/known_hosts；已知主机指纹变化
  仍严格拒绝（防 MITM）。所以"trust-host"是可选预检，不是必经步骤。
"""
from __future__ import annotations

import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Callable, Dict, List, Optional

SCRIPT_DIR = Path(__file__).resolve().parent
PROJECT_ROOT = SCRIPT_DIR.parent
CONFIG_FILE = Path(os.environ.get("HOOKHUB_DEPLOY_CONF") or (SCRIPT_DIR / "deploy.conf"))
SCRIPT_NAME = Path(sys.argv[0]).name if sys.argv and sys.argv[0] else "deploy.py"

# Share the build recipe (CGO_ENABLED=0 / -trimpath / -ldflags="-s -w") with
# scripts/build.py — single source of truth, so changing build flags there
# automatically propagates to production deploys.
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))
import build as _build  # noqa: E402  (sys.path tweak above is intentional)


# ----------------------------- 输出着色 -----------------------------
def _setup_windows_console() -> None:
    """Windows 控制台默认 GBK + 不支持 ANSI 转义；统一切到 UTF-8 + VT。"""
    if sys.platform != "win32":
        return
    try:
        import ctypes

        kernel32 = ctypes.windll.kernel32
        kernel32.SetConsoleOutputCP(65001)
        kernel32.SetConsoleCP(65001)
        for std_handle in (-11, -12):  # STDOUT, STDERR
            handle = kernel32.GetStdHandle(std_handle)
            mode = ctypes.c_uint32()
            if kernel32.GetConsoleMode(handle, ctypes.byref(mode)):
                # ENABLE_VIRTUAL_TERMINAL_PROCESSING = 0x0004
                kernel32.SetConsoleMode(handle, mode.value | 0x0004)
    except Exception:
        pass
    for stream in (sys.stdout, sys.stderr):
        reconfigure = getattr(stream, "reconfigure", None)
        if reconfigure is not None:
            try:
                reconfigure(encoding="utf-8")
            except Exception:
                pass


_setup_windows_console()
_USE_COLOR = sys.stdout.isatty() and not os.environ.get("NO_COLOR")

C_INFO = "\033[36m" if _USE_COLOR else ""
C_OK = "\033[32m" if _USE_COLOR else ""
C_WARN = "\033[33m" if _USE_COLOR else ""
C_ERR = "\033[31m" if _USE_COLOR else ""
C_OFF = "\033[0m" if _USE_COLOR else ""


def info(msg: str) -> None:
    print(f"{C_INFO}[deploy]{C_OFF} {msg}")


def ok(msg: str) -> None:
    print(f"{C_OK}[deploy]{C_OFF} {msg}")


def warn(msg: str) -> None:
    print(f"{C_WARN}[deploy]{C_OFF} {msg}")


def error(msg: str) -> None:
    print(f"{C_ERR}[deploy]{C_OFF} {msg}", file=sys.stderr)


def die(msg: str, code: int = 1) -> None:
    error(msg)
    sys.exit(code)


# ----------------------------- 配置解析 -----------------------------
# 兼容 bash KEY=VALUE 写法（含 KEY="...", KEY='...'，行内 `# comment`）。
# 不支持任意 bash 表达式，但 deploy.conf.example 里的写法全覆盖。
_CONF_LINE_RE = re.compile(
    r"""^\s*
        (?:export\s+)?
        (?P<key>[A-Za-z_][A-Za-z0-9_]*)
        \s*=\s*
        (?P<value>.*?)
        \s*$""",
    re.VERBOSE,
)


def _strip_inline_comment(value: str) -> str:
    """去掉行内注释；# 前必须是空白（与 bash 行为一致），且不在引号内。"""
    out: List[str] = []
    quote: Optional[str] = None
    prev_ws = True  # 行首视为空白，方便处理 `# 整行` 的情况
    i = 0
    while i < len(value):
        c = value[i]
        if quote is None:
            if c in ("'", '"'):
                quote = c
                out.append(c)
                prev_ws = False
            elif c == "#" and prev_ws:
                break
            else:
                out.append(c)
                prev_ws = c.isspace()
        else:
            out.append(c)
            if c == "\\" and i + 1 < len(value):
                out.append(value[i + 1])
                i += 2
                continue
            if c == quote:
                quote = None
        i += 1
    return "".join(out).rstrip()


def _unquote(value: str) -> str:
    if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
        return value[1:-1]
    return value


def load_config(path: Path) -> Dict[str, str]:
    if not path.is_file():
        die(
            f"配置文件不存在：{path}\n"
            f"执行：cp scripts/deploy.conf.example scripts/deploy.conf 后再填写",
            code=2,
        )
    conf: Dict[str, str] = {}
    for raw in path.read_text(encoding="utf-8").splitlines():
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        m = _CONF_LINE_RE.match(raw)
        if not m:
            continue
        value = _unquote(_strip_inline_comment(m.group("value")))
        conf[m.group("key")] = value
    return conf


_PLACEHOLDER_RE = re.compile(r"<[^>]+>")


def _looks_like_placeholder(value: str) -> bool:
    """识别 deploy.conf 模板里的 <...> 占位符，避免用户忘填就跑 ssh。"""
    return bool(_PLACEHOLDER_RE.search(value))


class Config:
    """从 deploy.conf 派生出的运行时配置。键名/默认值与 deploy.sh 完全一致。"""

    def __init__(self, raw: Dict[str, str]):
        self.host = self._req(raw, "DEPLOY_SSH_HOST")
        self.user = self._req(raw, "DEPLOY_SSH_USER")
        self.port = raw.get("DEPLOY_SSH_PORT") or "22"
        key_raw = raw.get("DEPLOY_SSH_KEY") or ""
        if key_raw and _looks_like_placeholder(key_raw):
            die(
                f"DEPLOY_SSH_KEY 还是占位符 {key_raw}，"
                f"请在 {CONFIG_FILE} 中改成真实的 pem/密钥路径（留空 = 走默认密钥）",
                code=2,
            )
        self.key = os.path.expanduser(key_raw)
        self.remote_dir = raw.get("DEPLOY_REMOTE_DIR") or "/opt/myapp/hookhub"
        self.log_dir = raw.get("DEPLOY_LOG_DIR") or "/var/log/myapp/hookhub"
        self.service_user = raw.get("DEPLOY_SERVICE_USER") or "hookhub"
        self.service_name = raw.get("DEPLOY_SERVICE_NAME") or "hookhub"
        self.goos = raw.get("DEPLOY_GOOS") or "linux"
        self.goarch = raw.get("DEPLOY_GOARCH") or "amd64"

        env_file = raw.get("DEPLOY_ENV_FILE") or ".env.production"
        env_path = Path(env_file)
        if not env_path.is_absolute():
            env_path = PROJECT_ROOT / env_path
        self.env_file = env_path

        self.local_binary = (
            PROJECT_ROOT / "target" / "dist" / f"{self.goos}-{self.goarch}" / "hookhub"
        )

    @staticmethod
    def _req(raw: Dict[str, str], key: str) -> str:
        value = raw.get(key, "").strip()
        if not value:
            die(f"请在 {CONFIG_FILE} 中设置 {key}", code=2)
        if _looks_like_placeholder(value):
            die(
                f"{key} 还是占位符 {value}，请在 {CONFIG_FILE} 中填上真实值",
                code=2,
            )
        return value

    @property
    def ssh_target(self) -> str:
        return f"{self.user}@{self.host}"


# ----------------------------- ssh / scp 封装 -----------------------------
class Remote:
    def __init__(self, cfg: Config):
        self.cfg = cfg

    def _ssh_opts(self) -> List[str]:
        # accept-new：新主机自动写 known_hosts（且打印 warning），已知主机指纹
        # 变化仍严格拒绝（防 MITM）。配合 BatchMode 满足无人值守 + 安全。
        opts = [
            "-p", self.cfg.port,
            "-o", "BatchMode=yes",
            "-o", "ConnectTimeout=10",
            "-o", "StrictHostKeyChecking=accept-new",
        ]
        if self.cfg.key:
            opts += ["-i", self.cfg.key]
        return opts

    def _scp_opts(self) -> List[str]:
        opts = [
            "-P", self.cfg.port,
            "-o", "BatchMode=yes",
            "-o", "ConnectTimeout=10",
            "-o", "StrictHostKeyChecking=accept-new",
        ]
        if self.cfg.key:
            opts += ["-i", self.cfg.key]
        return opts

    def run(
        self,
        remote_cmd: str,
        *,
        check: bool = True,
        quiet: bool = False,
        tty: bool = False,
    ) -> subprocess.CompletedProcess:
        cmd = ["ssh", *self._ssh_opts()]
        if tty:
            cmd.append("-t")
        cmd += [self.cfg.ssh_target, remote_cmd]
        kwargs: Dict[str, object] = {}
        if quiet:
            kwargs["stdout"] = subprocess.DEVNULL
            kwargs["stderr"] = subprocess.DEVNULL
        return subprocess.run(cmd, check=check, **kwargs)

    def upload(self, local: Path, remote_path: str) -> None:
        cmd = [
            "scp",
            *self._scp_opts(),
            str(local),
            f"{self.cfg.ssh_target}:{remote_path}",
        ]
        subprocess.run(cmd, check=True)

    def sudo_script(self, script: str) -> None:
        """把 script 当作 stdin 喂给远端 `sudo bash -se`。

        注意：script 是字面量字符串，里面的 `$VAR` / `$(...)` 不会被本地展开，
        全部由远端 bash 求值；本地需要的值用 f-string 嵌进去。

        以 bytes 形式写 stdin（而不是 text=True）。这是关键 —— 在 Windows
        上 text=True 会做 universal-newlines 转换，把 `\\n` 翻译成 `\\r\\n`，
        远端 bash 收到带 `\\r` 的行后会把 `\\r` 当作 token 一部分（典型症状：
        `bash: line 1: set: pipefail\\r: invalid option name`）。强制以 LF
        发送即可彻底避免。
        """
        cmd = ["ssh", *self._ssh_opts(), self.cfg.ssh_target, "sudo bash -se"]
        payload = script.replace("\r\n", "\n").encode("utf-8")
        proc = subprocess.run(cmd, input=payload)
        if proc.returncode != 0:
            raise subprocess.CalledProcessError(proc.returncode, cmd)


# ----------------------------- 预检 -----------------------------
def preflight_ssh(cfg: Config, remote: Remote) -> None:
    info(f"测试 ssh：{cfg.ssh_target} (port {cfg.port})")
    if remote.run("true", check=False, quiet=True).returncode != 0:
        error("ssh 连不上。常见原因：")
        if not _is_host_trusted(cfg.host):
            error(
                f"  1) host key 未信任（known_hosts 里没有 {cfg.host}） →  "
                f"python {SCRIPT_NAME} trust-host"
            )
        else:
            error(f"  1) host key 不匹配 → python {SCRIPT_NAME} trust-host --force")
        error(
            f"  2) 密钥不对/没指定 → 检查 DEPLOY_SSH_KEY="
            f"{cfg.key or '(默认密钥/ssh-agent)'}，pem 在 Windows 上还要收紧 ACL"
        )
        error(f"  3) 防火墙/安全组未放行 {cfg.port} 端口")
        sys.exit(1)
    if remote.run("sudo -n true", check=False, quiet=True).returncode != 0:
        error(f"远端用户 {cfg.user} 没有免密 sudo。")
        error(
            f"解决方法（在服务器上执行一次）："
            f"echo '{cfg.user} ALL=(ALL) NOPASSWD:ALL' "
            f"| sudo tee /etc/sudoers.d/{cfg.user}"
        )
        sys.exit(1)
    ok("ssh + sudo OK")


def _known_hosts_path() -> Path:
    return Path.home() / ".ssh" / "known_hosts"


def _is_host_trusted(host: str) -> bool:
    """known_hosts 里是否已有 host 的指纹。无 ssh-keygen 时返回 True（不打扰）。"""
    known_hosts = _known_hosts_path()
    if not known_hosts.is_file():
        return False
    keygen = shutil.which("ssh-keygen")
    if keygen is None:
        return True
    proc = subprocess.run(
        [keygen, "-F", host, "-f", str(known_hosts)],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        check=False,
    )
    return proc.returncode == 0


# ----------------------------- 工具 -----------------------------
def _human_size(num: float) -> str:
    for unit in ("B", "K", "M", "G", "T"):
        if num < 1024:
            return f"{int(num)}{unit}" if unit == "B" else f"{num:.1f}{unit}"
        num /= 1024
    return f"{num:.1f}P"


# ----------------------------- 子命令 -----------------------------
def cmd_build(cfg: Config) -> None:
    info(f"交叉编译 {cfg.goos}/{cfg.goarch}")
    rc = _build.build_one(
        goos=cfg.goos,
        goarch=cfg.goarch,
        out_path=cfg.local_binary,
    )
    if rc != 0:
        raise subprocess.CalledProcessError(rc, ["go", "build"])
    size = _human_size(cfg.local_binary.stat().st_size)
    ok(f"构建完成：{cfg.local_binary} ({size})")


def cmd_test(cfg: Config) -> None:
    """部署前预检：跑全量 go test。失败即拒绝部署。"""
    info("运行 go test ./... （部署前预检；--no-tests 可跳过）")
    try:
        go = str(_build.find_go())
    except FileNotFoundError as exc:
        die(str(exc), code=2)
    rc = subprocess.call(
        [go, "test", "./..."],
        cwd=str(PROJECT_ROOT),
    )
    if rc != 0:
        die(
            f"go test 失败 (exit={rc})，已拒绝部署。"
            f"修复测试后重试，或加 --no-tests 强制跳过。",
            code=rc or 1,
        )
    ok("测试通过")


def cmd_trust_host(cfg: Config, *, force: bool = False) -> None:
    """安全地把 DEPLOY_SSH_HOST 的 host key 写到 ~/.ssh/known_hosts。

    设计上是"可选预检"：deploy.py 默认 ssh 选项已带 StrictHostKeyChecking=
    accept-new，第一次跑 init/deploy 时会自动接受新主机。这个子命令在你想
    先核对指纹再接受（防 MITM 的严谨流程）、或者远端 host key 变了需要刷新
    时使用。

    用 ssh 自身代替 ssh-keyscan：后者会和服务器走完整 KEX 协商，有时会撞
    上 Windows OpenSSH 客户端对新 PQ-safe KEX 算法（如 sntrup761x25519）
    实现不完整的兼容问题；ssh 直接跑实际握手更稳定，附带验证 pem 真的能用。
    """
    known_hosts = _known_hosts_path()
    known_hosts.parent.mkdir(parents=True, exist_ok=True)
    if not known_hosts.exists():
        known_hosts.touch()

    if _is_host_trusted(cfg.host) and not force:
        ok(f"{cfg.host} 已经在 {known_hosts} 里了")
        ok("无需操作。若服务器重装/换机导致指纹改变，加 --force 重新拉取。")
        _print_known_fingerprint(cfg.host)
        return

    if force and _is_host_trusted(cfg.host):
        info(f"--force：先删除 {cfg.host} 旧的 host key")
        keygen = shutil.which("ssh-keygen")
        if keygen is None:
            die("找不到 ssh-keygen，无法删除旧 host key。", code=2)
        subprocess.run(
            [keygen, "-R", cfg.host, "-f", str(known_hosts)],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            check=False,
        )

    info(f"通过 ssh accept-new 接受 {cfg.host}:{cfg.port} 的 host key")
    cmd = [
        "ssh",
        "-p", cfg.port,
        "-o", "BatchMode=yes",
        "-o", "ConnectTimeout=10",
        "-o", "StrictHostKeyChecking=accept-new",
    ]
    if cfg.key:
        cmd += ["-i", cfg.key]
    cmd += [cfg.ssh_target, "true"]

    rc = subprocess.run(cmd).returncode
    if rc != 0:
        die(
            "ssh 连接失败，host key 未写入。"
            "检查 host/port/pem 是否正确、防火墙是否放行。",
            code=rc or 1,
        )

    _print_known_fingerprint(cfg.host)
    ok(f"现在可以跑：python {SCRIPT_NAME} init")


def _print_known_fingerprint(host: str) -> None:
    """从 known_hosts 里把已写入的 host key 指纹打印出来供肉眼核对。"""
    keygen = shutil.which("ssh-keygen")
    if keygen is None:
        return
    proc = subprocess.run(
        [keygen, "-F", host, "-l", "-f", str(_known_hosts_path())],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        check=False,
    )
    if proc.returncode != 0 or not proc.stdout:
        return
    print()
    print(
        "已写入 known_hosts 的指纹（请与服务器侧核对，例如在服务器上跑 "
        "`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`）："
    )
    for line in proc.stdout.splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        print(f"  {stripped}")
    print()


def cmd_init(cfg: Config, remote: Remote) -> None:
    preflight_ssh(cfg, remote)

    info("在远端创建系统用户 + 目录")
    remote.sudo_script(
        f"""\
set -euo pipefail
if ! id -u "{cfg.service_user}" >/dev/null 2>&1; then
  useradd --system --home "{cfg.remote_dir}" --shell /usr/sbin/nologin "{cfg.service_user}"
  echo "[remote] created user {cfg.service_user}"
else
  echo "[remote] user {cfg.service_user} already exists"
fi
# 应用目录：二进制 + .env。0755 让程序能读到 .env（但 .env 自身是 0600）。
install -d -m 0755 -o "{cfg.service_user}" -g "{cfg.service_user}" \\
  "{cfg.remote_dir}" "{cfg.remote_dir}/bin"
# 日志目录：独立于应用目录，便于 logrotate / 备份策略单独管理。
install -d -m 0750 -o "{cfg.service_user}" -g "{cfg.service_user}" \\
  "{cfg.log_dir}"
echo "[remote] app dir : {cfg.remote_dir}"
echo "[remote] log dir : {cfg.log_dir}"
"""
    )
    ok("系统用户与目录就绪")

    info("渲染并上传 systemd unit")
    unit_template = SCRIPT_DIR / "hookhub.service"
    if not unit_template.is_file():
        die(f"systemd 模板缺失：{unit_template}", code=2)
    rendered = (
        unit_template.read_text(encoding="utf-8")
        .replace("@@SERVICE_USER@@", cfg.service_user)
        .replace("@@REMOTE_DIR@@", cfg.remote_dir)
        .replace("@@LOG_DIR@@", cfg.log_dir)
    )

    tmp_path: Optional[Path] = None
    try:
        with tempfile.NamedTemporaryFile(
            "w",
            delete=False,
            suffix=".service",
            encoding="utf-8",
            newline="\n",
        ) as tmp:
            tmp.write(rendered)
            tmp_path = Path(tmp.name)
        remote.upload(tmp_path, f"/tmp/{cfg.service_name}.service")
    finally:
        if tmp_path is not None:
            try:
                tmp_path.unlink()
            except OSError:
                pass

    remote.sudo_script(
        f"""\
set -euo pipefail
install -m 0644 "/tmp/{cfg.service_name}.service" "/etc/systemd/system/{cfg.service_name}.service"
rm -f "/tmp/{cfg.service_name}.service"
systemctl daemon-reload
systemctl enable "{cfg.service_name}" >/dev/null
echo "[remote] /etc/systemd/system/{cfg.service_name}.service installed + enabled"
"""
    )
    ok("systemd unit 安装并已 enable")

    if cfg.env_file.is_file():
        _push_env(cfg, remote, skip_restart=True)
    else:
        warn(f"未找到 {cfg.env_file}，跳过 .env 上传")
        warn(f"请创建后执行：{SCRIPT_NAME} config")

    ok(f"init 完成。下一步：{SCRIPT_NAME} deploy")


def _push_env(cfg: Config, remote: Remote, *, skip_restart: bool) -> None:
    if not cfg.env_file.is_file():
        die(f"环境变量文件不存在：{cfg.env_file}", code=2)

    info(f"上传 {cfg.env_file} -> {cfg.remote_dir}/.env")
    remote.upload(cfg.env_file, "/tmp/hookhub.env")
    remote.sudo_script(
        f"""\
set -euo pipefail
install -o "{cfg.service_user}" -g "{cfg.service_user}" -m 0600 \\
  /tmp/hookhub.env "{cfg.remote_dir}/.env"
rm -f /tmp/hookhub.env
echo "[remote] .env installed (0600, owner={cfg.service_user})"
"""
    )
    ok(".env 已更新")

    if skip_restart:
        return

    is_active = (
        remote.run(
            f"systemctl is-active --quiet {shlex.quote(cfg.service_name)}",
            check=False,
            quiet=True,
        ).returncode
        == 0
    )
    if is_active:
        cmd_restart(cfg, remote)
    else:
        warn(f"服务尚未启动，跳过 restart。准备好后跑：{SCRIPT_NAME} deploy")


def cmd_config(cfg: Config, remote: Remote) -> None:
    preflight_ssh(cfg, remote)
    _push_env(cfg, remote, skip_restart=False)


def cmd_deploy(cfg: Config, remote: Remote, *, skip_tests: bool = False) -> None:
    preflight_ssh(cfg, remote)
    if skip_tests:
        warn("已跳过部署前 go test")
    else:
        cmd_test(cfg)
    cmd_build(cfg)

    info("上传二进制到远端")
    remote.upload(cfg.local_binary, "/tmp/hookhub.new")

    remote.sudo_script(
        f"""\
set -euo pipefail
if [[ -f "{cfg.remote_dir}/bin/hookhub" ]]; then
  cp -p "{cfg.remote_dir}/bin/hookhub" "{cfg.remote_dir}/bin/hookhub.prev"
fi
install -o "{cfg.service_user}" -g "{cfg.service_user}" -m 0755 \\
  /tmp/hookhub.new "{cfg.remote_dir}/bin/hookhub"
rm -f /tmp/hookhub.new
systemctl restart "{cfg.service_name}"
sleep 1
if systemctl is-active --quiet "{cfg.service_name}"; then
  echo "[remote] {cfg.service_name} is active"
else
  echo "[remote] {cfg.service_name} failed to start" >&2
  systemctl status "{cfg.service_name}" --no-pager -n 30 >&2 || true
  exit 1
fi
"""
    )
    ok(f"部署完成。查看日志：{SCRIPT_NAME} logs")


def cmd_rollback(cfg: Config, remote: Remote) -> None:
    preflight_ssh(cfg, remote)
    info("回滚到上一个版本")
    remote.sudo_script(
        f"""\
set -euo pipefail
if [[ ! -f "{cfg.remote_dir}/bin/hookhub.prev" ]]; then
  echo "[remote] 没有 hookhub.prev，无法回滚" >&2
  exit 1
fi
mv "{cfg.remote_dir}/bin/hookhub"      "{cfg.remote_dir}/bin/hookhub.failed.$(date +%Y%m%d-%H%M%S)"
mv "{cfg.remote_dir}/bin/hookhub.prev" "{cfg.remote_dir}/bin/hookhub"
systemctl restart "{cfg.service_name}"
sleep 1
systemctl is-active --quiet "{cfg.service_name}"
echo "[remote] rolled back. 失败的二进制保留为 hookhub.failed.<时间戳>"
"""
    )
    ok("回滚完成")


def cmd_restart(cfg: Config, remote: Remote) -> None:
    info("重启服务")
    remote.run(f"sudo systemctl restart {shlex.quote(cfg.service_name)}")
    ok("已重启")


def cmd_stop(cfg: Config, remote: Remote) -> None:
    info("停止服务")
    remote.run(f"sudo systemctl stop {shlex.quote(cfg.service_name)}")
    ok("已停止")


def cmd_start(cfg: Config, remote: Remote) -> None:
    info("启动服务")
    remote.run(f"sudo systemctl start {shlex.quote(cfg.service_name)}")
    ok("已启动")


def cmd_status(cfg: Config, remote: Remote) -> None:
    remote.run(f"sudo systemctl status {shlex.quote(cfg.service_name)} --no-pager")


def cmd_logs(cfg: Config, remote: Remote) -> None:
    remote.run(f"sudo journalctl -fu {shlex.quote(cfg.service_name)}", tty=True)


# ----------------------------- help -----------------------------
def cmd_help(cfg: Optional[Config]) -> None:
    svc = cfg.service_name if cfg else "<service>"
    goos = cfg.goos if cfg else "<goos>"
    goarch = cfg.goarch if cfg else "<goarch>"

    lines = [
        "hookhub 远程部署助手 (python)",
        "",
        "用法:",
        f"  {SCRIPT_NAME} <命令> [选项]",
        "",
        "命令:",
        "  trust-host 把 DEPLOY_SSH_HOST 的 host key 写入 known_hosts",
        "             （第一次连新服务器必须先跑一次；BatchMode 不允许交互式 yes/no）",
        "             选项: --force  指纹变了时强制刷新",
        "  init       首次部署：建用户/目录/systemd unit/上传 .env",
        f"  build      仅本地交叉编译（{goos}/{goarch}）",
        "  test       仅跑 go test ./...（部署前预检的独立入口）",
        "  deploy     go test -> build -> 上传 -> restart（默认日常更新流程）",
        "             选项: --no-tests  跳过部署前 go test",
        "  config     仅上传 .env，并按需 restart 服务",
        f"  restart    sudo systemctl restart {svc}",
        f"  start      sudo systemctl start   {svc}",
        f"  stop       sudo systemctl stop    {svc}",
        f"  status     sudo systemctl status  {svc}",
        f"  logs       sudo journalctl -fu    {svc} (Ctrl+C 退出)",
        "  rollback   恢复上一个二进制（hookhub.prev -> hookhub），并 restart",
        "  help       显示本帮助",
    ]
    if cfg is not None:
        lines += [
            "",
            "环境:",
            f"  配置文件 = {CONFIG_FILE}",
            f"  目标主机 = {cfg.ssh_target} (port {cfg.port})",
            f"  应用目录 = {cfg.remote_dir}",
            f"  日志目录 = {cfg.log_dir}",
            f"  服务名   = {cfg.service_name}",
            f"  目标架构 = {cfg.goos}/{cfg.goarch}",
            f"  env file = {cfg.env_file}",
        ]
    print("\n".join(lines))


# ----------------------------- entrypoint -----------------------------
def _safe_load_config() -> Optional[Config]:
    """help 子命令需要尝试读配置，但不应在缺失时退出。"""
    if not CONFIG_FILE.is_file():
        return None
    try:
        return Config(load_config(CONFIG_FILE))
    except SystemExit:
        return None


def main(argv: List[str]) -> int:
    cmd = argv[0] if argv else "help"
    rest = argv[1:]

    if cmd in ("help", "-h", "--help"):
        cmd_help(_safe_load_config())
        return 0

    # 本地命令（不需要远端 ssh）
    if cmd == "build":
        cfg = Config(load_config(CONFIG_FILE))
        try:
            cmd_build(cfg)
        except subprocess.CalledProcessError as exc:
            error(f"命令失败 (exit={exc.returncode})")
            return exc.returncode or 1
        return 0

    if cmd == "test":
        cfg = Config(load_config(CONFIG_FILE))
        try:
            cmd_test(cfg)
        except subprocess.CalledProcessError as exc:
            error(f"命令失败 (exit={exc.returncode})")
            return exc.returncode or 1
        return 0

    if cmd == "trust-host":
        force = any(flag in rest for flag in ("--force", "-f"))
        unknown = [arg for arg in rest if arg not in ("--force", "-f")]
        if unknown:
            error(f"trust-host 不认识的参数：{' '.join(unknown)}")
            return 2
        cfg = Config(load_config(CONFIG_FILE))
        try:
            cmd_trust_host(cfg, force=force)
        except subprocess.CalledProcessError as exc:
            error(f"命令失败 (exit={exc.returncode})")
            return exc.returncode or 1
        return 0

    # 远端命令统一签名
    handlers: Dict[str, Callable[[Config, Remote], None]] = {
        "init": cmd_init,
        "config": cmd_config,
        "restart": cmd_restart,
        "stop": cmd_stop,
        "start": cmd_start,
        "status": cmd_status,
        "logs": cmd_logs,
        "rollback": cmd_rollback,
    }

    if cmd == "deploy":
        skip_tests = any(flag in rest for flag in ("--no-tests", "--skip-tests"))
        unknown = [
            arg for arg in rest if arg not in ("--no-tests", "--skip-tests")
        ]
        if unknown:
            error(f"deploy 不认识的参数：{' '.join(unknown)}")
            return 2
        cfg = Config(load_config(CONFIG_FILE))
        remote = Remote(cfg)
        try:
            cmd_deploy(cfg, remote, skip_tests=skip_tests)
        except subprocess.CalledProcessError as exc:
            error(f"命令失败 (exit={exc.returncode})")
            return exc.returncode or 1
        except KeyboardInterrupt:
            return 130
        return 0

    if cmd not in handlers:
        error(f"未知命令：{cmd}")
        cmd_help(_safe_load_config())
        return 2

    cfg = Config(load_config(CONFIG_FILE))
    remote = Remote(cfg)
    try:
        handlers[cmd](cfg, remote)
    except subprocess.CalledProcessError as exc:
        error(f"命令失败 (exit={exc.returncode})")
        return exc.returncode or 1
    except KeyboardInterrupt:
        return 130
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
