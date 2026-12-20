#!/usr/bin/env python3
"""Print the license texts for everything linked into a Go package on all release targets."""
import os
from pathlib import Path
import re
import subprocess
import sys

root = Path(__file__).resolve().parents[1]
modules = {}
for system in ("darwin", "linux"):
    for arch in ("arm64", "amd64"):
        listed = subprocess.check_output(
            ["go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", sys.argv[1]],
            cwd=root, text=True, env=dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0"))
        for line in filter(None, listed.splitlines()):
            name, version, directory = line.split("\t")
            modules[f"{name} {version}"] = Path(directory)

version, goroot = subprocess.check_output(["go", "env", "GOVERSION", "GOROOT"], text=True).split("\n")[:2]
sources = [(f"Go standard library and runtime {version}", [Path(goroot) / "LICENSE", Path(goroot) / "PATENTS"])]
for name, directory in sorted(modules.items()):
    files = sorted(f for f in directory.iterdir()
                   if re.search(r"^(licen[sc]e|copying|notice|patents)|-license\.", f.name, re.I))
    if not files:
        raise SystemExit(f"No license file for {name}")
    sources.append((name, files))
if any(name.startswith("github.com/go-shiori/go-readability ") for name in modules):
    sources.append(("Readability.js, the basis of go-readability", [root / "licenses/readability-js.txt"]))

print("Tailread includes the following third-party software.")
for name, files in sources:
    for file in files:
        print(f"\n{'=' * 78}\n{name}: {file.name}\n{'=' * 78}\n")
        print(file.read_text(encoding="utf-8").strip())
