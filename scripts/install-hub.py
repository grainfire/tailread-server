#!/usr/bin/env python3
"""Check this Mac as a Tailread hub. Only --install changes launchd or Serve."""
import argparse
import json
import os
from pathlib import Path
import platform
import plistlib
import re
import shutil
import subprocess
import time

folder = Path(__file__).resolve().parent
packaged = (folder / "bin").is_dir()
root = folder if packaged else folder.parent
home = Path.home()
label = "net.tailread.hub"
domain = f"gui/{os.getuid()}"
service = f"{domain}/{label}"
plist = home / "Library/LaunchAgents" / (label + ".plist")
data = home / "Library/Application Support/Tailread"
binary = home / ".local/bin/tailread"
target = "http://127.0.0.1:8787"


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def check_serve(host):
    config = json.loads(run("tailscale", "serve", "status", "--json") or "{}") or {}
    name = host + ":443"
    if any((config.get("AllowFunnel") or {}).values()):
        raise SystemExit("Funnel is active. Refusing to publish Tailread.")
    web = config.get("Web") or {}
    if "443" in (config.get("TCP") or {}) or name in web:
        if web.get(name, {}).get("Handlers") != {"/": {"Proxy": target}}:
            raise SystemExit("Tailscale port 443 is already in use.")
        return True
    return False


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--install", action="store_true")
    args = parser.parse_args()
    os.umask(0o077)
    state = json.loads(run("tailscale", "status", "--json"))
    node = state["Self"]
    host = node["DNSName"].rstrip(".")
    login = state.get("User", {}).get(str(node["UserID"]), {}).get("LoginName")
    if state["BackendState"] != "Running" or not node["Online"] or not login or node.get("Tags"):
        raise SystemExit("Connect Tailscale with the owner's personal account.")
    if host not in (state.get("CertDomains") or []):
        raise SystemExit("Enable Tailscale HTTPS certificates for this node.")
    serving = check_serve(host)
    run("launchctl", "print", domain)
    if binary.exists() and not plist.exists() and not (data / plist.name).exists():
        raise SystemExit(f"Unmanaged executable at {binary}.")
    if plist.exists():
        old = plistlib.loads(plist.read_bytes())
        if old.get("ProgramArguments", [])[:2] != [str(binary), "serve"]:
            raise SystemExit(f"Unexpected launch agent at {plist}.")
    config = dict(Label=label, RunAtLoad=True, KeepAlive=True, Umask=0o077,
                  ProgramArguments=[str(binary), "serve", "-data", str(data),
                                    "-port", "8787", "-tailscale-login", login],
                  StandardErrorPath=str(data / "hub.log"))
    build = root / "build"
    build.mkdir(exist_ok=True)
    draft = build / plist.name
    draft.write_bytes(plistlib.dumps(config))
    print(run("plutil", "-lint", draft))
    url = f"https://{host}"
    print(f"Owner identity available. Funnel off. Hub address: {url}")
    if packaged:
        arch = {"x86_64": "amd64", "arm64": "arm64"}[platform.machine()]
        executable = root / "bin" / ("darwin-" + arch)
        run(executable, "--help")
    else:
        executable = build / "tailread"
    if not args.install:
        print("Check only. No changes to launchd or Tailscale.")
        return
    if not packaged:
        run("go", "build", "-o", executable, ".")
    for folder in [data, binary.parent, plist.parent]:
        folder.mkdir(parents=True, exist_ok=True)
    for src, dst in [(executable, binary), (draft, plist)]:
        temp = dst.with_suffix(".new")
        shutil.copy(src, temp)
        temp.replace(dst)
    if subprocess.run(["launchctl", "print", service], stdout=subprocess.DEVNULL,
                      stderr=subprocess.DEVNULL).returncode == 0:
        run("launchctl", "bootout", service)
    run("launchctl", "bootstrap", domain, plist)
    for _ in range(40):
        proc = subprocess.run(["curl", "--noproxy", "*", "-s", "-o", "/dev/null", "-w",
                               "%{http_code}", "--max-time", "2", target + "/v1/items"],
                              capture_output=True, text=True)
        if proc.stdout == "403":
            pid = re.search(r"(?m)^\s*pid = (\d+)$", run("launchctl", "print", service))
            if pid and subprocess.run(["lsof", "-nP", "-a", "-p", pid[1],
                                       "-iTCP@127.0.0.1:8787", "-sTCP:LISTEN"],
                                      stdout=subprocess.DEVNULL).returncode == 0:
                break
        time.sleep(.25)
    else:
        raise SystemExit(f"Hub did not start with identity checks. Inspect {data}/hub.log")
    if not serving and not check_serve(host):
        print(run("tailscale", "serve", "--bg", "--https=443", target))
    if not check_serve(host):
        raise SystemExit("Missing Tailscale Serve route.")
    run("curl", "--noproxy", "*", "-fsS", "--retry", "3", "--max-time", "30",
        "-o", "/dev/null", url + "/v1/items")
    print(run(binary, "setup", url))
    print(f"""
The hub is ready. On each of your other devices, install the client and run:
  tailread setup
If it does not find this hub, run:
  tailread setup {url}""")


if __name__ == "__main__":
    os.chdir(root)
    main()
