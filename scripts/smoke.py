#!/usr/bin/env python3
"""Exercise the compiled CLI against a disposable local hub."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import urllib.error
import urllib.request
from contextlib import contextmanager

root = Path(__file__).resolve().parents[1]
binary = root / "build/tailread"


@contextmanager
def hub(directory, *options):
    with subprocess.Popen([binary, "serve", "-port", "0", "-data", directory, *options],
                          stderr=subprocess.PIPE, text=True) as proc:
        try:
            line = proc.stderr.readline().strip()
            assert "Library http://127.0.0.1:" in line, line
            yield line.split()[-1].removesuffix("/library")
        finally:
            proc.terminate()


def request(path="", method="GET", body=None, expected=200, headers=None):
    req = urllib.request.Request(base + path, data=body, method=method, headers=headers or {})
    try:
        res = urllib.request.urlopen(req, timeout=10)
    except urllib.error.HTTPError as err:
        res = err
    with res:
        data = res.read()
        assert res.code == expected, (path, res.code, data[:200])
        return data, res.headers.get("ETag")


def setup(*args, url="", expected=0):
    res = subprocess.run([binary, "setup", *args], capture_output=True, text=True, stdin=subprocess.DEVNULL,
                         env=dict(os.environ, TAILREAD_URL=url))
    assert (res.returncode == 0) == (expected == 0), res
    return res.stdout + res.stderr


def add(*args, data=None):
    return json.loads(subprocess.check_output([binary, "add", *args], input=data,
                      env=dict(os.environ, TAILREAD_URL=base)))


def cli(*args, data=None):
    return subprocess.check_output([binary, *args], input=data, env=dict(os.environ, TAILREAD_URL=base))


subprocess.run(["go", "build", "-o", binary, "."], cwd=root, check=True)
with tempfile.TemporaryDirectory() as tmp:
    settings = Path(tmp) / "home"
    settings.mkdir()
    os.environ.update(HOME=str(settings), XDG_CONFIG_HOME=str(settings / "config"))
    tmp = str(Path(tmp) / "data")
    with hub(tmp) as base:
        items = "/v1/items"
        assert "tailread setup" in setup("-show", expected=1)
        assert "http://127.0.0.1" in setup(base)
        assert setup("-show").startswith(base + " (from ")
        assert setup("-show", url="http://localhost:1").startswith("http://localhost:1 (from TAILREAD_URL)")
        assert ("tailread setup " + base).encode() in request("/connect")[0]
        assert request(items)[0] == b"[]"
        subprocess.run([binary, "status"], env=dict(os.environ, TAILREAD_URL=base), check=True)
        text = b"# Reading notes\n\nRead offline."
        args = ["-title", "<test>", "-key", "saved", "-"]
        item = add(*args, data=text)
        assert add(*args, data=text) == item
        path = items + "/" + item["id"]
        assert request(path + "/body") == (text, '"' + hashlib.sha256(text).hexdigest() + '"')
        assert b"&lt;test&gt;" in request("/library")[0]
        pdf = settings / "sample.pdf"
        pdf.write_bytes(b"%PDF-1.4\n%%EOF\n")
        doc = add(str(pdf))
        assert doc["kind"] == "pdf"
        assert request(items + "/" + doc["id"] + "/body")[0] == pdf.read_bytes()
        manifest, tag = request(items)
        assert json.loads(manifest) == [doc, item]
        tagged = add("-tag", "Smoke", "-tag", "notes", "-", data=b"# Tagged\n\nSmoke test body.")
        assert tagged["tags"] == ["notes", "smoke"], tagged
        found = json.loads(cli("search", "-json", "-tag", "smoke", "smoke test"))
        assert [i["id"] for i in found["items"]] == [tagged["id"]], found
        assert b"Smoke test body." in cli("read", tagged["id"])
        cli("tag", "extra", "-", data=tagged["id"].encode())
        cli("favorite", tagged["id"])
        assert json.loads(cli("tags", "-json"))[0] == {"tag": "extra", "count": 1}
        listed = json.loads(cli("list", "-json", "-favorite"))["items"]
        assert listed[0]["tags"] == ["extra", "notes", "smoke"] and listed[0]["favorite"], listed
        noted = add("-m", "For the <Clement> memo", "-", data=b"# Noted\n\nTerms sheet.")
        assert noted["note"] == "For the <Clement> memo", noted
        assert [i["id"] for i in json.loads(cli("search", "-json", "clement"))["items"]] == [noted["id"]]
        assert b"&lt;Clement&gt;" in request("/library")[0] and b"<Clement>" not in request("/library")[0]
        assert b"note: Board prep" in cli("note", noted["id"], "Board prep")
        patched = json.loads(request(items + "/" + noted["id"], "PATCH", b'{"note":null}',
                                     headers={"Content-Type": "application/json"})[0])
        assert "note" not in patched, patched
        request(items + "/" + noted["id"], "PATCH", b'{"note":3}', 400, {"Content-Type": "application/json"})
        cli("delete", tagged["id"])
        manifest, tag = request(items)
        request(items, headers={"If-None-Match": tag}, expected=304)
        request(items, "POST", b'{"url":"http://127.0.0.1/"}', 422, {"Content-Type":"application/json"})
        request(items, "POST", b'{}', 403, {"Origin":"https://example.org"})
        request(items, "POST", b'{"text":"a","url":"http://example.org"}', 400,
                {"Content-Type":"application/json"})
        if "--online" in sys.argv:
            article = add("https://go.dev/doc/effective_go")
            assert article["kind"] == "article", article
            assert b"Go" in request(items + "/" + article["id"] + "/body")[0]
            remote = add("https://www.w3.org/WAI/ER/tests/xhtml/testfiles/resources/pdf/dummy.pdf")
            assert remote["kind"] == "pdf", remote
            pdf.write_bytes(request(items + "/" + remote["id"] + "/body")[0])
            uploaded = add(str(pdf))
            assert uploaded["body_sha256"] == remote["body_sha256"]
            print("PASS live article extraction, remote PDF and multipart round trip")
    with hub(tmp) as base:
        assert request(path + "/body")[0] == text
        archive = path + "/archive"
        archived = request(archive, "POST")[0]
        assert json.loads(archived)["status"] == "archived"
        assert request(archive, "POST")[0] == archived
        assert b"&lt;test&gt;" in request("/library?view=archived")[0]
        assert request(items)[1] != tag
        assert json.loads(request(archive, "POST", b'{"archived":false}')[0])["status"] == "inbox"
        deleted = request(path, "DELETE")[0]
        assert json.loads(deleted)["status"] == "deleted"
        assert request(archive, "POST")[0] == request(path, "DELETE")[0] == deleted
        assert json.loads(deleted) in json.loads(request(items)[0])
        request(path + "/body", expected=404)
    with hub(tmp, "-tailscale-login", "owner@example.org") as base:
        request(items, expected=403)
        request("/v1/hub", expected=403)
        assert "access denied" in setup(base, expected=1)
        request(items, headers={"Tailscale-User-Login":"other@example.org"}, expected=403)
        request(items, headers={"Tailscale-User-Login":"owner@example.org"})
    print("PASS CLI, setup, PDF, library, manifest, restart, offline conflicts, identity checks")
