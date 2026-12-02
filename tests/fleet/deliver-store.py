# A stand-in for fleetmgr-store, the delivery store, answering the HTTP API of
# the Interfaces section of the host-delivery plan, so that fleetmgr deliver
# can be checked end to end before the real store is in; the real one can
# replace it later. It serves one hostname, over HTTPS, and checks what the
# real store checks of each request:
# - the maintainer's: the string it rebuilds itself from the method, its own
#   hostname (never the Host header), the path and the X-Fleet-* headers,
#   verified with ssh-keygen -Y verify -n fleet-store against the store's
#   signers file before the body is read; the time within five minutes, and
#   each nonce once;
# - CI's: a bearer token it issued itself, for the audience
#   fleet-store:<hostname>, each taken once; CI may only add versions to an
#   id that exists;
# - every upload's body: its SHA-256 the signed one, its first line
#   age-encryption.org/v1; the same content id as the newest version is a
#   204, a manifest older than the newest version's a 409.
# It also stands in for GitHub's token endpoint, GET /token, which takes
# the bearer the job would have and the audience.
# It keeps the versions in STOREDIR/<id>/<seq>.age, and their records in
# STOREDIR/versions.json, and logs every request, one line each.
#
# python3 deliver-store.py CERT KEY PORTFILE LOGFILE STOREDIR SIGNERS HOSTNAME
import datetime
import hashlib
import json
import os
import re
import secrets
import ssl
import subprocess
import sys
import tempfile
from http.server import BaseHTTPRequestHandler, HTTPServer

cert, key, portfile, logfile, storedir, signers, hostname = sys.argv[1:]
log = open(logfile, "a", buffering=1)
versions = {}  # id -> [ {seq, sha256, content_id, manifest_time, identity, size} ]
issued = set()
nonces = set()
HEX32 = re.compile(r"^[0-9a-f]{32}$")
HEX64 = re.compile(r"^[0-9a-f]{64}$")
TIME = re.compile(r"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$")


def save():
    with open(os.path.join(storedir, "versions.json"), "w") as f:
        json.dump(versions, f)


class Refused(Exception):
    def __init__(self, status, reason):
        self.status, self.reason = status, reason


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, doc=None, body=b"", **headers):
        if doc is not None:
            body = json.dumps(doc).encode()
            headers.setdefault("Content_Type", "application/json")
        self.send_response(status)
        for name, value in headers.items():
            self.send_header(name.replace("_", "-"), value)
        if status not in (204, 304):
            self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD" and status not in (204, 304):
            self.wfile.write(body)
        log.write("-> %d %s\n" % (status, (doc or {}).get("error", "") if isinstance(doc, dict) else ""))

    def identity(self, body_sha, content_id, manifest_time):
        auth = self.headers.get("Authorization", "")
        if auth.startswith("Bearer "):
            token = auth[len("Bearer "):]
            if token not in issued:
                raise Refused(401, "token not issued, or used before")
            issued.discard(token)
            return "ci"
        h = self.headers
        t, nonce, principal, line = h.get("X-Fleet-Time", ""), h.get("X-Fleet-Nonce", ""), h.get("X-Fleet-Principal", ""), h.get("X-Fleet-Signature", "")
        if not TIME.match(t) or not HEX32.match(nonce) or not principal or not line:
            raise Refused(401, "no identity")
        when = datetime.datetime.strptime(t, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
        if abs((datetime.datetime.now(datetime.timezone.utc) - when).total_seconds()) > 300:
            raise Refused(401, "stale time")
        if nonce in nonces:
            raise Refused(401, "nonce used before")
        for v, pattern in ((body_sha, HEX64), (content_id, HEX64), (manifest_time, TIME)):
            if v != "-" and not pattern.match(v):
                raise Refused(400, "malformed")
        text = "".join(f + "\n" for f in ("fleet-store-v1", self.command, hostname, self.path.split("?")[0],
                                           body_sha, content_id, manifest_time, t, nonce))
        armour = "-----BEGIN SSH SIGNATURE-----\n" + "\n".join(line[i:i + 70] for i in range(0, len(line), 70)) + \
            "\n-----END SSH SIGNATURE-----\n"
        with tempfile.NamedTemporaryFile("w", suffix=".sig", delete=False) as f:
            f.write(armour)
        try:
            r = subprocess.run(["ssh-keygen", "-Y", "verify", "-n", "fleet-store", "-f", signers, "-I", principal, "-s", f.name],
                               input=text.encode(), capture_output=True)
        finally:
            os.unlink(f.name)
        if r.returncode != 0:
            raise Refused(401, "bad signature")
        nonces.add(nonce)
        log.write("signed by %s:\n%s" % (principal, text))
        return "maintainer"

    def body(self, want_sha):
        n = int(self.headers.get("Content-Length") or 0)
        data = self.rfile.read(n) if n else b""
        if hashlib.sha256(data).hexdigest() != want_sha:
            raise Refused(422, "the body does not match its hash")
        return data

    def serve(self):
        path = self.path.split("?")[0]
        log.write("%s %s\n" % (self.command, path))
        try:
            m = re.fullmatch(r"/v1/(bundles|upload)/([^/]+)", path)
            if self.command == "GET" and path == "/token":
                query = dict(p.split("=", 1) for p in self.path.split("?", 1)[1].split("&") if "=" in p)
                if self.headers.get("Authorization") != "bearer ask-github" or \
                        query.get("audience", "").replace("%3A", ":") != "fleet-store:" + hostname:
                    raise Refused(403, "not this job, or not this audience")
                token = secrets.token_hex(16)
                issued.add(token)
                return self.reply(200, {"count": 1, "value": token})
            if self.command == "POST" and path == "/v1/check":
                want = self.headers.get("X-Fleet-Content-SHA256", "")
                self.identity(want, "-", "-")
                items = json.loads(self.body(want))["items"]
                if len(items) > 1000:
                    raise Refused(400, "too many items")
                changed, unknown = [], []
                for it in items:
                    vs = versions.get(it["id"], [])
                    if not vs:
                        unknown.append(it["id"])
                    elif vs[-1]["content_id"] != it["content_id"]:
                        changed.append(it["id"])
                return self.reply(200, {"changed": changed, "unknown": unknown})
            if m and not HEX32.match(m[2]):
                raise Refused(404, "no such id")
            if self.command == "PUT" and m and m[1] == "upload":
                ident, h = m[2], self.headers
                want, cid, mtime = h.get("X-Fleet-Content-SHA256", ""), h.get("X-Fleet-Content-ID", ""), h.get("X-Fleet-Manifest-Time", "")
                who = self.identity(want, cid, mtime)
                vs = versions.get(ident, [])
                if who == "ci" and not vs:
                    raise Refused(403, "CI cannot create an id")
                data = self.body(want)
                if not data.startswith(b"age-encryption.org/v1\n"):
                    raise Refused(422, "not age")
                if vs and vs[-1]["content_id"] == cid:
                    return self.reply(204)
                if vs and mtime < vs[-1]["manifest_time"]:
                    raise Refused(409, "older manifest")
                seq = len(vs) + 1
                os.makedirs(os.path.join(storedir, ident), exist_ok=True)
                with open(os.path.join(storedir, ident, "%d.age" % seq), "wb") as f:
                    f.write(data)
                vs.append({"seq": seq, "sha256": want, "content_id": cid, "manifest_time": mtime, "identity": who, "size": len(data)})
                versions[ident] = vs
                save()
                return self.reply(201, {"seq": seq})
            if self.command in ("GET", "HEAD") and m and m[1] == "bundles":
                vs = versions.get(m[2], [])
                if not vs:
                    raise Refused(404, "not found")
                v = vs[-1]
                with open(os.path.join(storedir, m[2], "%d.age" % v["seq"]), "rb") as f:
                    data = f.read()
                if self.headers.get("If-None-Match") == '"%s"' % v["sha256"]:
                    return self.reply(304, ETag='"%s"' % v["sha256"])
                return self.reply(200, body=data, ETag='"%s"' % v["sha256"], X_Fleet_Seq=str(v["seq"]),
                                  Content_Type="application/octet-stream", Cache_Control="no-store")
            raise Refused(404 if self.command in ("GET", "HEAD", "PUT", "POST") else 405, "no such path")
        except Refused as r:
            return self.reply(r.status, {"error": r.reason})

    do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = do_PATCH = serve


server = HTTPServer(("127.0.0.1", 0), Handler)
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(cert, key)
server.socket = tls.wrap_socket(server.socket, server_side=True)
with open(portfile, "w") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
