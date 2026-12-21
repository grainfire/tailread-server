#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
client=$work/tailread-client
server=$work/tailread-server
mkdir -p "$client/bin" "$client/tailread" "$server/bin"
cp skill/SKILL.md "$client/tailread/"
cp scripts/install-client.sh "$client/install.sh"
cp scripts/install-hub.py docs/hub.md "$server/"
cp LICENSE "$client/"
cp LICENSE "$server/"
python3 scripts/notices.py ./cmd/tailread-client > "$client/THIRD_PARTY_NOTICES.txt"
python3 scripts/notices.py . > "$server/THIRD_PARTY_NOTICES.txt"
export CGO_ENABLED=0 COPYFILE_DISABLE=1
for GOOS in darwin linux; do
  for GOARCH in arm64 amd64; do
    export GOOS GOARCH
    target=$GOOS-$GOARCH
    go build -trimpath -ldflags="-s -w" -o "$client/bin/$target" ./cmd/tailread-client
    go build -trimpath -ldflags="-s -w" -o "$server/bin/$target" .
  done
done
# Python writes the same archive on macOS and Linux, without the builder's user name or file attributes.
python3 - "$work" <<'PY'
import sys, tarfile

def anonymous(entry):
    entry.uid = entry.gid = 0
    entry.uname = entry.gname = ""
    return entry

for name in ("tailread-client", "tailread-server"):
    with tarfile.open(f"dist/{name}.tar.gz", "w:gz") as archive:
        archive.add(f"{sys.argv[1]}/{name}", name, filter=anonymous)

import os, zipfile
with zipfile.ZipFile("dist/tailread-chrome-extension.zip", "w", zipfile.ZIP_DEFLATED) as archive:
    for root, dirs, files in os.walk("extension"):
        dirs.sort()
        for file in sorted(files):
            path = os.path.join(root, file)
            info = zipfile.ZipInfo(os.path.join("tailread-chrome-extension", os.path.relpath(path, "extension")), (1980, 1, 1, 0, 0, 0))
            info.external_attr = 0o644 << 16
            info.compress_type = zipfile.ZIP_DEFLATED
            with open(path, "rb") as f:
                archive.writestr(info, f.read())
PY
cd dist
# Many Linux systems have sha256sum only.
command -v shasum >/dev/null && sum="shasum -a 256" || sum=sha256sum
$sum tailread-client.tar.gz tailread-server.tar.gz tailread-chrome-extension.zip > SHA256SUMS
