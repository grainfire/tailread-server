#!/usr/bin/env python3
"""Check this Mac or Linux computer as a Tailread hub.
Only --install and --uninstall change its services or Tailscale Serve."""
import argparse
import json
import os
from pathlib import Path
import platform
import plistlib
import pwd
import re
import shlex
import shutil
import socket
import subprocess
import time

folder = Path(__file__).resolve().parent
packaged = (folder / "bin").is_dir()
root = folder if packaged else folder.parent


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def attempt(*args):
    """Run a command that may fail, without showing its output."""
    return subprocess.run(args, capture_output=True, text=True)


class Mac:
    system = "darwin"
    commands = ["tailscale", "curl", "launchctl"]
    label = "net.tailread.hub"

    def __init__(self):
        home = Path.home()
        self.domain = f"gui/{os.getuid()}"
        self.service = f"{self.domain}/{self.label}"
        self.data = home / "Library/Application Support/Tailread"
        self.binary = home / ".local/bin/tailread"
        self.unit = home / "Library/LaunchAgents" / (self.label + ".plist")
        self.logs = f"{self.data}/hub.log"

    def check(self):
        run("launchctl", "print", self.domain)
        if self.binary.exists() and not self.unit.exists() and not (self.data / self.unit.name).exists():
            raise SystemExit(f"Unmanaged executable at {self.binary}.")

    def installed(self):
        return plistlib.loads(self.unit.read_bytes()).get("ProgramArguments", [])

    def write(self, draft, args):
        config = dict(Label=self.label, RunAtLoad=True, KeepAlive=True, Umask=0o077,
                      ProgramArguments=args, StandardErrorPath=self.logs)
        draft.write_bytes(plistlib.dumps(config))
        print(run("plutil", "-lint", draft))

    def loaded(self):
        return attempt("launchctl", "print", self.service).returncode == 0

    def start(self):
        if self.loaded():
            run("launchctl", "bootout", self.service)
        run("launchctl", "bootstrap", self.domain, self.unit)

    def remove(self):
        if self.loaded():
            run("launchctl", "bootout", self.service)
        # The saved copy also tells a later install that the executable is ours.
        shutil.move(self.unit, self.data / self.unit.name)

    def listening(self, port):
        pid = re.search(r"(?m)^\s*pid = (\d+)$", attempt("launchctl", "print", self.service).stdout)
        return bool(pid) and attempt("lsof", "-nP", "-a", "-p", pid[1], f"-iTCP@127.0.0.1:{port}",
                                     "-sTCP:LISTEN").returncode == 0


def quote(arg):
    """Quote one ExecStart argument for systemd."""
    arg = arg.replace("\\", "\\\\").replace('"', '\\"').replace("%", "%%").replace("$", "$$")
    return f'"{arg}"'


class Linux:
    system = "linux"
    commands = ["tailscale", "curl", "systemctl"]
    name = "tailread-hub.service"
    logs = "journalctl --user -u tailread-hub"

    def __init__(self):
        home = Path.home()

        def base(variable, default):
            path = Path(os.environ.get(variable) or "")
            return path if path.is_absolute() else home / default
        self.config = base("XDG_CONFIG_HOME", ".config")
        self.data = base("XDG_DATA_HOME", ".local/share") / "tailread"
        self.binary = home / ".local/bin/tailread"
        self.unit = self.config / "systemd/user" / self.name
        self.user = pwd.getpwuid(os.getuid()).pw_name

    def check(self):
        if os.environ.get("SUDO_USER"):
            raise SystemExit("Run this as your own user, without sudo.")
        if attempt("systemctl", "--user", "show-environment").returncode:
            raise SystemExit("systemd user services are not available. Sign in to this computer "
                             "directly or over SSH as the hub's user, then try again.")
        # The client installs to the same path, so replace any Tailread but nothing else.
        if self.binary.exists() and "usage: tailread" not in attempt(self.binary, "--help").stdout:
            raise SystemExit(f"{self.binary} is not Tailread. Move it, then try again.")

    def installed(self):
        line = re.search(r"(?m)^ExecStart=(.*)$", self.unit.read_text())
        return [arg.replace("%%", "%").replace("$$", "$") for arg in shlex.split(line[1])] if line else []

    def write(self, draft, args):
        draft.write_text(f"""[Unit]
Description=Tailread hub

[Service]
ExecStart={" ".join(map(quote, args))}
Restart=on-failure
RestartSec=5
UMask=0077

[Install]
WantedBy=default.target
""")

    def start(self):
        run("systemctl", "--user", "daemon-reload")
        run("systemctl", "--user", "--quiet", "enable", self.name)
        run("systemctl", "--user", "restart", self.name)

    def remove(self):
        run("systemctl", "--user", "--quiet", "disable", "--now", self.name)
        self.unit.unlink()
        run("systemctl", "--user", "daemon-reload")

    def listening(self, port):
        pid = attempt("systemctl", "--user", "show", "-p", "MainPID", "--value", self.name).stdout.strip()
        return pid not in ("", "0") and owns_listener(pid, port)

    def advise(self):
        """Print optional steps. None of them stop the hub from working."""
        if not shutil.which("pdftotext"):
            for manager, package in [("pacman", "poppler"), ("zypper", "poppler-tools"),
                                     ("apt", "poppler-utils"), ("dnf", "poppler-utils"),
                                     ("apk", "poppler-utils")]:
                if shutil.which(manager):
                    break
            else:
                package = "poppler or poppler-utils"
            print(f"pdftotext is missing, so text inside PDFs will not be searchable. Install {package}.")
        if attempt("loginctl", "show-user", self.user, "-p", "Linger", "--value").stdout.strip() != "yes":
            print("The hub runs only while you are logged in. To keep it running, also after a restart, run:\n"
                  f"  sudo loginctl enable-linger {shlex.quote(self.user)}")


def owns_listener(pid, port):
    """Report whether a process listens on this loopback port, from Linux's /proc."""
    address = f"0100007F:{port:04X}"
    rows = [line.split() for line in Path("/proc/net/tcp").read_text().splitlines()[1:]]
    sockets = {f"socket:[{row[9]}]" for row in rows if row[1] == address and row[3] == "0A"}
    try:
        return any(os.readlink(fd) in sockets for fd in Path(f"/proc/{pid}/fd").iterdir())
    except OSError:
        return False


def is_free(port):
    with socket.socket() as probe:
        # Like the hub, ignore connections that are still closing.
        probe.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            probe.bind(("127.0.0.1", port))
            probe.listen()
            return True
        except PermissionError:
            raise SystemExit(f"Port {port} is reserved for the system. Use --port with 1024 or higher.")
        except OSError:
            return False


def choose_port(system, requested, saved):
    """Return the hub's port. Only a first install may move off a busy default."""
    port = requested or saved or 8787
    if is_free(port) or system.listening(port):
        return port
    if requested or saved:
        raise SystemExit(f"Port {port} on this computer is used by another program. "
                         "Choose another one with --port.")
    for other in range(port + 1, port + 100):
        if is_free(other):
            print(f"Port {port} is used by another program. Using {other} instead.")
            return other
    raise SystemExit("No free port found. Choose one with --port.")


def local(port):
    return f"http://127.0.0.1:{port}"


def serve_status():
    return json.loads(run("tailscale", "serve", "status", "--json") or "{}") or {}


def serve_route(host, https_port, target, previous=None):
    """Return what Serve does on this port: None, or the hub address it points to."""
    config = serve_status()
    name = f"{host}:{https_port}"
    if any((config.get("AllowFunnel") or {}).values()):
        raise SystemExit("Funnel is active. Refusing to publish Tailread.")
    web = config.get("Web") or {}
    if str(https_port) in (config.get("TCP") or {}) or name in web:
        handlers = web.get(name, {}).get("Handlers")
        for known in (target, previous):
            if known and handlers == {"/": {"Proxy": known}}:
                return known
        raise SystemExit(f"Tailscale port {https_port} is already in use. "
                         "Choose another one with --https-port.")
    return None


def operator_help(system):
    raise SystemExit("Tailscale does not let you change Serve yet. Allow it once, then run this again:\n"
                     f"  sudo tailscale set --operator={shlex.quote(system.user)}")


def check_operator(system):
    """Stop early if Serve would refuse this user. Older versions may not report it."""
    proc = attempt("tailscale", "debug", "prefs")
    try:
        operator = json.loads(proc.stdout)["OperatorUser"]
    except (ValueError, KeyError, TypeError):
        return
    if os.getuid() != 0 and operator != system.user:
        operator_help(system)


def serve(system, *args):
    proc = attempt("tailscale", "serve", *args)
    if proc.returncode:
        if system.system == "linux" and "denied" in proc.stderr.lower():
            operator_help(system)
        raise SystemExit(f"tailscale serve failed: {proc.stderr.strip() or proc.stdout.strip()}")
    return proc.stdout.strip()


def option(args, name):
    """Read a flag from the installed service's command."""
    return args[args.index(name) + 1] if name in args[:-1] else None


def read_installed(system):
    if not system.unit.exists():
        return []
    args = system.installed()
    if args[:2] != [str(system.binary), "serve"]:
        raise SystemExit(f"Unexpected service at {system.unit}.")
    # A changed XDG_DATA_HOME must not make an update start an empty library.
    system.data = Path(option(args, "-data") or system.data)
    return args


def install(system, args):
    state = json.loads(run("tailscale", "status", "--json"))
    if state["BackendState"] != "Running":
        raise SystemExit("Connect Tailscale with the owner's personal account.")
    node = state["Self"]
    host = node["DNSName"].rstrip(".")
    login = (state.get("User") or {}).get(str(node["UserID"]), {}).get("LoginName")
    if not node["Online"] or not login or node.get("Tags"):
        raise SystemExit("Connect Tailscale with the owner's personal account.")
    if host not in (state.get("CertDomains") or []):
        raise SystemExit("Enable Tailscale HTTPS certificates for this node.")
    system.check()
    old = read_installed(system)
    settings = system.data / "install.json"
    try:
        saved = json.loads(settings.read_text()) if settings.exists() else {}
        old_port = int(option(old, "-port") or 0) or None
        saved_port, saved_https = int(saved.get("port", 0)), int(saved.get("https_port", 443))
    except (ValueError, TypeError, AttributeError):
        raise SystemExit(f"Invalid settings in {settings} or {system.unit}.")
    https_port = args.https_port or saved_https
    port = choose_port(system, args.port, old_port or saved_port)
    target = local(port)
    previous = local(old_port) if old_port else None
    route = serve_route(host, https_port, target, previous)
    if system.system == "linux" and route != target:
        check_operator(system)
    build = root / "build"
    build.mkdir(exist_ok=True)
    draft = build / system.unit.name
    system.write(draft, [str(system.binary), "serve", "-data", str(system.data),
                         "-port", str(port), "-tailscale-login", login])
    url = f"https://{host}" + ("" if https_port == 443 else f":{https_port}")
    print(f"Owner identity available. Funnel off. Hub address: {url}")
    if packaged:
        arch = {"x86_64": "amd64", "arm64": "arm64", "aarch64": "arm64"}.get(platform.machine())
        if not arch:
            raise SystemExit(f"No Tailread build for {platform.machine()} processors.")
        executable = root / "bin" / f"{system.system}-{arch}"
        run(executable, "--help")
    else:
        executable = build / "tailread"
        if not shutil.which("go"):
            raise SystemExit("Building from source needs Go. Install it, or use the release download.")
    if not args.install:
        if system.system == "linux":
            print(f"Hub: {target}\nLibrary folder: {system.data}\nService: {system.unit}")
            system.advise()
            print("Check only. No changes to systemd or Tailscale.")
        else:
            print("Check only. No changes to launchd or Tailscale.")
        return

    if not packaged:
        run("go", "build", "-o", executable, ".")
    for directory in [system.data, system.binary.parent, system.unit.parent]:
        directory.mkdir(parents=True, exist_ok=True)
    if system.system == "linux":
        system.data.chmod(0o700)
    if settings.exists() or (port, https_port) != (8787, 443):
        settings.write_text(json.dumps(dict(port=port, https_port=https_port)) + "\n")
    for src, dst in [(executable, system.binary), (draft, system.unit)]:
        temp = dst.with_suffix(".new")
        shutil.copy(src, temp)
        temp.replace(dst)
    system.start()
    for _ in range(40):
        code = attempt("curl", "--noproxy", "*", "-s", "-o", "/dev/null", "-w", "%{http_code}",
                       "--max-time", "2", target + "/v1/items").stdout
        if code == "403" and system.listening(port):
            break
        time.sleep(.25)
    else:
        raise SystemExit(f"Hub did not start with identity checks. Inspect {system.logs}")
    if serve_route(host, https_port, target, previous) != target:
        print(serve(system, "--bg", f"--https={https_port}", target))
    if serve_route(host, https_port, target) != target:
        raise SystemExit("Missing Tailscale Serve route.")
    # Reach Serve even where this computer does not use Tailscale's DNS.
    resolve = [] if system.system == "darwin" else ["--resolve", f"{host}:{https_port}:{node['TailscaleIPs'][0]}"]
    run("curl", "--noproxy", "*", *resolve, "-fsS", "--retry", "3", "--max-time", "30",
        "-o", "/dev/null", url + "/v1/items")
    if old and saved_https != https_port:
        remove_routes({previous}, system, only=saved_https)
    connect_client(system, url)
    if system.system == "linux":
        system.advise()
    print("\nThe hub is ready. On each of your other devices, install the client and run:")
    if https_port == 443:
        print("  tailread setup\nIf it does not find this hub, run:")
    print(f"  tailread setup {url}")


def connect_client(system, url):
    """Point this computer's client at the hub, but keep another hub chosen on Linux."""
    if system.system == "darwin":
        print(run(system.binary, "setup", url))
        return
    saved = system.config / "tailread/client.json"
    if saved.exists():
        try:
            if json.loads(saved.read_text())["hub"] == url:
                return
        except (ValueError, KeyError, TypeError):
            pass
        print(f"Kept this computer's client settings in {saved}. To use this hub here, run:\n"
              f"  tailread setup {url}")
        return
    proc = attempt(system.binary, "setup", url)
    print(proc.stdout.strip() if proc.returncode == 0 else
          f"The hub works, but the client here is not connected yet: {proc.stderr.strip()}")


def remove_routes(targets, system, only=None):
    """Turn off HTTPS routes that lead only to the hub. Leave every other route alone."""
    config = serve_status()
    for name, site in (config.get("Web") or {}).items():
        port = name.rpartition(":")[2]
        secure = ((config.get("TCP") or {}).get(port) or {}).get("HTTPS")
        if secure and only in (None, int(port)) and \
                site.get("Handlers") in [{"/": {"Proxy": target}} for target in targets]:
            serve(system, f"--https={port}", "off")
            print(f"Removed the Tailscale Serve route on port {port}.")


def uninstall(system):
    old = read_installed(system)
    if not old:
        print(f"No Tailread hub service at {system.unit}. Nothing changed.")
        return
    system.check()
    # Remove the route first. Left behind, it would publish whatever uses the port next.
    if shutil.which("tailscale"):
        remove_routes({local(option(old, "-port") or 8787)}, system)
    system.remove()
    print(f"Removed the hub service.\nKept the library in {system.data}\n"
          f"Kept the tailread command at {system.binary}")


def port_number(text):
    port = int(text)
    if not 0 < port < 65536:
        raise ValueError
    return port


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group()
    action.add_argument("--install", action="store_true", help="install or update the hub")
    action.add_argument("--uninstall", action="store_true",
                        help="remove the service and its Serve route, but keep the library")
    parser.add_argument("--port", type=port_number, metavar="N",
                        help="local port (default: 8787, or the installed one)")
    parser.add_argument("--https-port", type=port_number, metavar="N",
                        help="Tailscale Serve port (default: 443, or the installed one)")
    args = parser.parse_args(argv)
    if args.uninstall and (args.port or args.https_port):
        parser.error("--uninstall does not take ports")
    os.umask(0o077)
    systems = {"Darwin": Mac, "Linux": Linux}
    if platform.system() not in systems:
        raise SystemExit("The hub runs on macOS and Linux.")
    system = systems[platform.system()]()
    for command in system.commands:
        if not shutil.which(command) and not (args.uninstall and command == "tailscale"):
            raise SystemExit(f"The {command} command was not found on PATH.")
    try:
        uninstall(system) if args.uninstall else install(system, args)
    except subprocess.CalledProcessError as error:
        raise SystemExit(f"Command failed: {shlex.join(map(str, error.cmd))}")


if __name__ == "__main__":
    os.chdir(root)
    main()
