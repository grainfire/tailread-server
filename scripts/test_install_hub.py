#!/usr/bin/env python3
"""Test the hub installer with fake system commands. Runs on any computer and changes nothing."""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import types
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("install_hub", Path(__file__).with_name("install-hub.py"))
hub = importlib.util.module_from_spec(spec)
spec.loader.exec_module(hub)

HOST = "hub.example.ts.net"
LOGIN = "owner@example.com"
CHECKS = {("tailscale", "status"), ("tailscale", "debug"), ("launchctl", "print"), ("plutil", "-lint"),
          ("systemctl", "--user show-environment"), ("systemctl", "--user show"), ("loginctl", "show-user")}


class World:
    """Stands in for systemd, launchd, Tailscale and curl."""

    def __init__(self, folder, name):
        self.name = name
        self.home = folder / "home"
        self.root = folder / "release"
        self.calls = []
        self.busy = set()
        self.running = None
        self.serve = {}
        self.operator = "me"
        self.linger = "yes"
        self.missing = set()
        self.client_url = None
        (self.root / "bin").mkdir(parents=True)
        self.home.mkdir()
        for target in ("darwin-arm64", "darwin-amd64", "linux-arm64", "linux-amd64"):
            (self.root / "bin" / target).write_text(target)

    def route(self, port, target, funnel=False):
        self.serve.setdefault("TCP", {})[str(port)] = {"HTTPS": True}
        self.serve.setdefault("Web", {})[f"{HOST}:{port}"] = {"Handlers": {"/": {"Proxy": target}}}
        if funnel:
            self.serve["AllowFunnel"] = {f"{HOST}:{port}": True}

    def routes(self):
        return {int(name.rpartition(":")[2]): site["Handlers"]["/"]["Proxy"]
                for name, site in self.serve.get("Web", {}).items()}

    def is_free(self, port):
        return port not in self.busy and port != self.running

    def installed_port(self):
        system = getattr(hub, "Mac" if self.name == "Darwin" else "Linux")()
        return int(hub.option(system.installed(), "-port"))

    def command(self, *args):
        args = [str(arg) for arg in args]
        self.calls.append(args)
        out, code, err = "", 0, ""
        line = " ".join(args)
        if line == "tailscale status --json":
            out = json.dumps(dict(BackendState="Running", CertDomains=[HOST], User={"1": {"LoginName": LOGIN}},
                                  Self=dict(DNSName=HOST + ".", UserID=1, Online=True,
                                            TailscaleIPs=["100.64.0.1"])))
        elif line == "tailscale serve status --json":
            out = json.dumps(self.serve)
        elif line == "tailscale debug prefs":
            out = json.dumps({"OperatorUser": self.operator})
        elif args[:2] == ["tailscale", "serve"]:
            port = next(arg for arg in args if arg.startswith("--https=")).partition("=")[2]
            if self.operator != "me" and self.name == "Linux":
                code, err = 1, "Access denied: serve config denied"
            elif args[-1] == "off":
                del self.serve["TCP"][port], self.serve["Web"][f"{HOST}:{port}"]
            else:
                self.route(port, args[-1])
        elif line.startswith(("systemctl --user restart", "launchctl bootstrap")):
            port = self.installed_port()
            self.running = None if port in self.busy else port
        elif line.startswith(("systemctl --user --quiet disable --now", "launchctl bootout")):
            self.running = None
        elif args[:3] == ["launchctl", "print", f"gui/{os.getuid()}/net.tailread.hub"]:
            out, code = ("\tpid = 42\n", 0) if self.running else ("", 113)
        elif args[0] == "lsof":
            code = 0 if f"-iTCP@127.0.0.1:{self.running}" in args else 1
        elif args[0] == "loginctl":
            out = self.linger
        elif args[0] == "curl" and "%{http_code}" in args:
            out = "403" if self.running and f"127.0.0.1:{self.running}/" in args[-1] else "000"
        elif args[-1] == "--help":
            text = Path(args[0]).read_text()
            out = "usage: tailread <command>" if text.startswith(("linux-", "darwin-")) else text
        elif len(args) > 1 and args[1] == "setup":
            self.client_url = args[2]
        return types.SimpleNamespace(stdout=out, stderr=err, returncode=code)

    def run(self, *args):
        proc = self.command(*args)
        if proc.returncode:
            raise subprocess.CalledProcessError(proc.returncode, args)
        return proc.stdout.strip()

    def which(self, command):
        return None if command in self.missing else "/usr/bin/" + command

    def changes(self):
        """Commands that change something, without the read-only ones."""
        quiet = {" ".join(pair) for pair in CHECKS} | {"tailscale serve status"}
        return [line for line in map(" ".join, self.calls)
                if not any(line.startswith(prefix) for prefix in quiet)
                and not line.startswith(("curl", "lsof")) and not line.endswith("--help")]


class InstallerTest(unittest.TestCase):
    name = "Linux"

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.world = world = World(Path(temp.name), self.name)
        mask = os.umask(0o077)
        self.addCleanup(os.umask, mask)
        patches = [mock.patch.multiple(hub, run=world.run, attempt=world.command, is_free=world.is_free,
                                       packaged=True, root=world.root),
                   mock.patch.object(hub.shutil, "which", world.which),
                   mock.patch.object(hub.time, "sleep", lambda _: None),
                   mock.patch.object(hub.platform, "system", lambda: self.name),
                   mock.patch.object(hub.platform, "machine", lambda: "x86_64"),
                   mock.patch.object(hub.pwd, "getpwuid", lambda _: types.SimpleNamespace(pw_name="me")),
                   mock.patch.object(hub.os, "getuid", lambda: 1000),
                   mock.patch.object(hub.Linux, "listening", lambda _, port: port == world.running),
                   mock.patch.dict(os.environ, HOME=str(world.home))]
        for patch in patches:
            patch.start()
            self.addCleanup(patch.stop)
        for variable in ("XDG_DATA_HOME", "XDG_CONFIG_HOME", "SUDO_USER"):
            os.environ.pop(variable, None)

    def main(self, *args):
        self.world.calls.clear()
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            hub.main(list(args))
        return out.getvalue()

    def fails(self, text, *args):
        with self.assertRaises(SystemExit) as caught:
            self.main(*args)
        self.assertIn(text, str(caught.exception))

    def files(self):
        return sorted(str(path.relative_to(self.world.home)) for path in self.world.home.rglob("*") if path.is_file())


class LinuxTest(InstallerTest):
    unit = ".config/systemd/user/tailread-hub.service"
    data = ".local/share/tailread"

    def test_check_changes_nothing(self):
        out = self.main()
        self.assertIn("Check only", out)
        self.assertEqual(self.world.changes(), [])
        self.assertEqual(self.files(), [])

    def test_install(self):
        out = self.main("--install")
        self.assertIn(f"tailread setup\nIf it does not find this hub, run:\n  tailread setup https://{HOST}\n", out)
        self.assertEqual(self.world.routes(), {443: "http://127.0.0.1:8787"})
        self.assertEqual(self.world.client_url, f"https://{HOST}")
        self.assertEqual((self.world.home / ".local/bin/tailread").read_text(), "linux-amd64")
        unit = (self.world.home / self.unit).read_text()
        self.assertIn(f'"serve" "-data" "{self.world.home / self.data}" "-port" "8787" '
                      f'"-tailscale-login" "{LOGIN}"', unit)
        self.assertIn("Restart=on-failure", unit)
        self.assertEqual(self.world.changes()[:4], [
            "systemctl --user daemon-reload", "systemctl --user --quiet enable tailread-hub.service",
            "systemctl --user restart tailread-hub.service",
            "tailscale serve --bg --https=443 http://127.0.0.1:8787"])

    def test_arm(self):
        with mock.patch.object(hub.platform, "machine", lambda: "aarch64"):
            self.main("--install")
        self.assertEqual((self.world.home / ".local/bin/tailread").read_text(), "linux-arm64")
        with mock.patch.object(hub.platform, "machine", lambda: "armv7l"):
            self.fails("No Tailread build for armv7l")

    def test_busy_default_moves_and_updates_reuse_it(self):
        self.world.busy = {8787, 8788}
        self.world.route(443, "http://127.0.0.1:3000")
        out = self.main("--install", "--https-port", "8443")
        self.assertIn("Port 8787 is used by another program. Using 8789 instead.", out)
        self.assertIn(f"run:\n  tailread setup https://{HOST}:8443\n", out)
        routes = {443: "http://127.0.0.1:3000", 8443: "http://127.0.0.1:8789"}
        self.assertEqual(self.world.routes(), routes)
        self.world.busy = set()
        self.main("--install")
        self.assertEqual((self.world.routes(), self.world.running), (routes, 8789))

    def test_busy_chosen_port(self):
        self.world.busy = {9000}
        self.fails("Port 9000 on this computer is used", "--install", "--port", "9000")
        self.assertEqual((self.world.changes(), self.files()), ([], []))

    def test_changing_ports_moves_the_route(self):
        self.main("--install")
        self.main("--install", "--port", "9000")
        self.assertEqual(self.world.routes(), {443: "http://127.0.0.1:9000"})
        self.main("--install", "--port", "9001", "--https-port", "8443")
        self.assertEqual(self.world.routes(), {8443: "http://127.0.0.1:9001"})

    def test_conflicting_route_and_funnel(self):
        self.world.route(443, "http://127.0.0.1:3000")
        self.fails("Tailscale port 443 is already in use", "--install")
        self.world.route(8443, "http://127.0.0.1:4000", funnel=True)
        self.fails("Funnel is active", "--install", "--https-port", "10000")
        self.assertEqual((self.world.changes(), self.files()), ([], []))

    def test_other_program_served_on_default_port(self):
        self.world.busy = {8787}
        self.world.route(443, "http://127.0.0.1:8787")
        self.fails("Tailscale port 443 is already in use", "--install")

    def test_operator(self):
        self.world.operator = ""
        self.fails("sudo tailscale set --operator=me", "--install")
        self.assertEqual((self.world.changes(), self.files()), ([], []))
        # An unreadable preference falls back to the error from Serve itself.
        with mock.patch.object(hub, "check_operator"):
            self.fails("sudo tailscale set --operator=me", "--install")

    def test_existing_client_and_settings_are_kept(self):
        binary = self.world.home / ".local/bin/tailread"
        settings = self.world.home / ".config/tailread/client.json"
        for path, text in [(binary, "linux-client"), (settings, '{"hub": "https://other.example.ts.net"}')]:
            path.parent.mkdir(parents=True)
            path.write_text(text)
        out = self.main("--install")
        self.assertIn("Kept this computer's client settings", out)
        self.assertIsNone(self.world.client_url)
        self.assertIn("other.example.ts.net", settings.read_text())
        self.assertEqual(binary.read_text(), "linux-amd64")

    def test_unrelated_files_are_refused(self):
        binary = self.world.home / ".local/bin/tailread"
        binary.parent.mkdir(parents=True)
        binary.write_text("something else")
        self.fails("is not Tailread", "--install")
        binary.unlink()
        unit = self.world.home / self.unit
        unit.parent.mkdir(parents=True)
        unit.write_text("[Service]\nExecStart=/usr/bin/other\n")
        self.fails("Unexpected service", "--install")
        self.fails("Unexpected service", "--uninstall")
        self.assertEqual(self.world.changes(), [])

    def test_sudo_is_refused(self):
        os.environ["SUDO_USER"] = "me"
        self.fails("without sudo", "--install")

    def test_data_folder(self):
        os.environ["XDG_DATA_HOME"] = str(self.world.home / 'my "50%" $data')
        self.main("--install")
        folder = self.world.home / 'my "50%" $data/tailread'
        self.assertEqual(hub.option(hub.Linux().installed(), "-data"), str(folder))
        # An update from a shell without the variable keeps the library.
        del os.environ["XDG_DATA_HOME"]
        self.main("--install")
        self.assertEqual(hub.option(hub.Linux().installed(), "-data"), str(folder))
        os.environ["XDG_DATA_HOME"] = "relative"
        self.assertEqual(hub.Linux().data, self.world.home / self.data)

    def test_advice(self):
        self.world.linger = "no"
        self.world.missing = {"pdftotext", "zypper", "apt", "dnf", "apk"}
        out = self.main("--install")
        self.assertIn("sudo loginctl enable-linger me", out)
        self.assertIn("Install poppler.", out)
        self.world.missing = {"pdftotext", "pacman", "zypper"}
        self.assertIn("Install poppler-utils.", self.main())
        self.world.linger, self.world.missing = "yes", set()
        out = self.main()
        self.assertNotIn("linger", out)
        self.assertNotIn("pdftotext", out)

    def test_uninstall_and_reinstall(self):
        self.world.route(443, "http://127.0.0.1:3000")
        self.main("--install", "--port", "9000", "--https-port", "8443")
        library = self.world.home / self.data / "tailread.db"
        library.write_text("library")
        self.main("--uninstall")
        self.assertEqual(self.world.routes(), {443: "http://127.0.0.1:3000"})
        self.assertIsNone(self.world.running)
        self.assertFalse((self.world.home / self.unit).exists())
        self.assertEqual(library.read_text(), "library")
        self.assertIn("Nothing changed", self.main("--uninstall"))
        self.assertEqual(self.world.changes(), [])
        self.main("--install")
        self.assertEqual(self.world.routes()[8443], "http://127.0.0.1:9000")

    def test_uninstall_leaves_a_changed_route(self):
        self.main("--install")
        self.world.route(443, "http://127.0.0.1:3000")
        self.main("--uninstall")
        self.assertEqual(self.world.routes(), {443: "http://127.0.0.1:3000"})

    def test_missing_command(self):
        self.world.missing = {"tailscale"}
        self.fails("tailscale command was not found", "--install")


class MacTest(InstallerTest):
    name = "Darwin"
    plist = "Library/LaunchAgents/net.tailread.hub.plist"

    def test_check_changes_nothing(self):
        self.assertIn("Check only. No changes to launchd or Tailscale.", self.main())
        self.assertEqual((self.world.changes(), self.files()), ([], []))

    def test_install_and_update(self):
        plist, domain = self.world.home / self.plist, f"gui/{os.getuid()}"
        setup = f"{self.world.home}/.local/bin/tailread setup https://{HOST}"
        self.main("--install")
        self.assertEqual(self.world.changes(), [
            f"launchctl bootstrap {domain} {plist}",
            "tailscale serve --bg --https=443 http://127.0.0.1:8787", setup])
        self.assertEqual(self.files(), [".local/bin/tailread", self.plist])
        self.assertEqual(hub.plistlib.loads(plist.read_bytes()), dict(
            Label="net.tailread.hub", RunAtLoad=True, KeepAlive=True, Umask=0o077,
            StandardErrorPath=f"{self.world.home}/Library/Application Support/Tailread/hub.log",
            ProgramArguments=[f"{self.world.home}/.local/bin/tailread", "serve", "-data",
                              f"{self.world.home}/Library/Application Support/Tailread",
                              "-port", "8787", "-tailscale-login", LOGIN]))
        self.main("--install")
        self.assertEqual(self.world.changes(), [
            f"launchctl bootout {domain}/net.tailread.hub", f"launchctl bootstrap {domain} {plist}", setup])

    def test_unmanaged_executable(self):
        binary = self.world.home / ".local/bin/tailread"
        binary.parent.mkdir(parents=True)
        binary.write_text("darwin-client")
        self.fails("Unmanaged executable", "--install")

    def test_uninstall_and_reinstall(self):
        self.main("--install", "--https-port", "8443")
        self.main("--uninstall")
        self.assertEqual(self.world.routes(), {})
        self.assertFalse((self.world.home / self.plist).exists())
        self.assertTrue((self.world.home / "Library/Application Support/Tailread/net.tailread.hub.plist").exists())
        self.main("--install")
        self.assertEqual(self.world.routes(), {8443: "http://127.0.0.1:8787"})


class PortTest(unittest.TestCase):
    def test_listener(self):
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
            listener.listen()
            self.assertFalse(hub.is_free(port))
            if Path("/proc/net/tcp").exists():
                self.assertTrue(hub.owns_listener(os.getpid(), port))
                self.assertFalse(hub.owns_listener(os.getppid(), port))
        self.assertTrue(hub.is_free(port))

    @unittest.skipUnless(shutil.which("systemd-analyze"), "needs systemd")
    def test_unit_is_valid(self):
        with tempfile.TemporaryDirectory() as folder:
            unit = Path(folder) / hub.Linux.name
            hub.Linux().write(unit, ["/bin/sh", "serve", "-data", '/tmp/a "b" 50% $HOME', "-tailscale-login", LOGIN])
            proc = subprocess.run(["systemd-analyze", "--user", "verify", unit], capture_output=True, text=True)
            self.assertNotIn(str(unit), proc.stderr)


if __name__ == "__main__":
    unittest.main()
