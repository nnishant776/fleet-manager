# A stand-in for an OCI registry, for the fleet-deliver check: the subset of
# the distribution API fleetmgr host deliver speaks, for one repository, checking
# each push as a fleetmgr delivery. It poses as ghcr.io and
# registry.example.org: fleetmgr reaches it as it reaches any https:// host,
# through HTTPS_PROXY, and it answers CONNECT for those two names alone (and for
# api.github.com, below),
# then serves TLS on the tunnel with a certificate for them that the check
# trusts. Over the tunnel:
# - a Bearer challenge on every request without a token it issued, naming
#   https://<host>/token as the realm; GET /token issues a token for the
#   scope asked, pull to anyone, push only with the Basic credentials of a
#   user it was given (USER:PASSWORD:IDENTITY), whose identity it records;
# - manifests by tag or digest, GET, HEAD and PUT; blobs by digest, GET and
#   HEAD; uploads, a POST answered with an absolute Location on the same
#   host, as Distribution answers, then a PUT with ?digest=;
# - every manifest pushed must be exactly the artifact of the OCI delivery
#   plan: the OCI manifest type, the artifact type, the empty config, one
#   layer of the age type holding an age file, and exactly the annotations
#   content-id, manifest-time and seq, seq one more than the tag's last.
# It keeps the blobs in DIR/blobs/<hex>, the versions in DIR/versions.json
# ({tag: [{seq, layer, content_id, manifest_time, identity, size,
# annotations}]}), and logs every request, one line each, never a token or a
# password.
# It also poses as api.github.com, for the one call fleetmgr makes of GitHub's
# API when it starts the inventory's workflow, and serves that name nothing
# else (no registry path, and every other request a 404):
# - POST /repos/example-org/inventory/actions/workflows/deliver.yml/dispatches,
#   with "Authorization: Bearer test-token" (401 otherwise) and the JSON body
#   {"ref": "main"} (422 otherwise), answered 204, and logged as the line
#   POST api.github.com /repos/example-org/inventory/actions/workflows/deliver.yml/dispatches {"ref": "main"}
#   once the request is accepted, never with the token.
#
# python3 deliver-registry.py CERT KEY PORTFILE LOGFILE DIR REPOSITORY USER:PASSWORD:IDENTITY...
import base64
import hashlib
import json
import os
import re
import secrets
import ssl
import sys
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

cert, key, portfile, logfile, root, repository = sys.argv[1:7]
users = {}
for spec in sys.argv[7:]:
    name, password, identity = spec.split(":", 2)
    users[name] = (password, identity)
log = open(logfile, "a", buffering=1)
lock = threading.Lock()
GITHUB = "api.github.com"
HOSTS = ("ghcr.io", "registry.example.org", GITHUB)
DISPATCH = "/repos/example-org/inventory/actions/workflows/deliver.yml/dispatches"
MANIFEST = "application/vnd.oci.image.manifest.v1+json"
EMPTY = "application/vnd.oci.empty.v1+json"
LAYER = "application/vnd.fleetmgr.delivery.v1.age"
ANNOTATIONS = {"dev.fleetmgr.content-id", "dev.fleetmgr.manifest-time", "dev.fleetmgr.seq"}
blobs, manifests, versions, tokens, uploads = {}, {}, {}, {}, {}
os.makedirs(os.path.join(root, "blobs"), exist_ok=True)
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(cert, key)


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


class Refused(Exception):
    def __init__(self, status, code, **headers):
        self.status, self.code, self.headers = status, code, headers


class Registry(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, body=b"", **headers):
        self.send_response(status)
        for name, value in headers.items():
            self.send_header(name.replace("_", "-"), value)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)
        log.write("-> %d\n" % status)

    def do_CONNECT(self):
        host, _, port = self.path.rpartition(":")
        log.write("CONNECT %s\n" % self.path)
        if host not in HOSTS or port != "443":
            self.send_error(403)
            return
        self.send_response(200, "Connection established")
        self.end_headers()
        self.close_connection = True
        try:
            conn = tls.wrap_socket(self.connection, server_side=True)
        except ssl.SSLError as e:
            log.write("TLS: %s\n" % e)
            return
        try:
            Registry(conn, self.client_address, self.server)
        finally:
            conn.close()

    def serve(self):
        if not isinstance(self.connection, ssl.SSLSocket):
            return self.reply(400)
        host = (self.headers.get("Host") or "").split(":")[0]
        path, _, query = self.path.partition("?")
        auth = self.headers.get("Authorization", "")
        if host == GITHUB:
            with lock:
                return self.github(path, auth)
        log.write("%s %s%s\n" % (self.command, path, " [authorized]" if auth else ""))
        with lock:
            try:
                self.route(host, path, dict(urllib.parse.parse_qsl(query)), auth)
            except Refused as r:
                body = json.dumps({"errors": [{"code": r.code, "message": r.code.lower()}]}).encode()
                self.reply(r.status, body, Content_Type="application/json", **r.headers)

    def github(self, path, auth):
        data = self.body()
        log.write("%s %s %s\n" % (self.command, GITHUB, path))
        if self.command != "POST" or path != DISPATCH:
            return self.reply(404, b'{"message": "Not Found"}', Content_Type="application/json")
        if auth != "Bearer test-token":
            return self.reply(401, b'{"message": "Bad credentials"}', Content_Type="application/json")
        try:
            doc = json.loads(data)
        except ValueError:
            doc = None
        if doc != {"ref": "main"}:
            return self.reply(422, b'{"message": "Validation Failed"}', Content_Type="application/json")
        log.write("%s %s %s %s\n" % (self.command, GITHUB, path, json.dumps(doc)))
        self.reply(204)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return self.rfile.read(n) if n else b""

    def route(self, host, path, query, auth):
        if path == "/token":
            scope = query.get("scope", "")
            if query.get("service") != host or scope not in ("repository:%s:pull" % repository, "repository:%s:pull,push" % repository):
                raise Refused(400, "SCOPE")
            identity, push = None, False
            if auth.startswith("Basic "):
                name, _, password = base64.b64decode(auth[6:]).decode().partition(":")
                if users.get(name, (None,))[0] != password:
                    raise Refused(401, "DENIED")
                identity, push = users[name][1], scope.endswith(",push")
            token = "tok-" + secrets.token_hex(16)
            tokens[token] = (identity, push)
            log.write("token for %s, %s\n" % (identity or "anyone", scope))
            return self.reply(200, json.dumps({"token": token}).encode(), Content_Type="application/json")
        m = re.fullmatch(r"/v2/(.+?)/(manifests|blobs)/(.+)", path)
        if not m or m[1] != repository:
            raise Refused(404, "NAME_UNKNOWN")
        writes = self.command in ("PUT", "POST")
        token = auth[len("Bearer "):] if auth.startswith("Bearer ") else None
        identity, push = tokens.get(token, (None, False))
        if token not in tokens or writes and not push:
            scope = "repository:%s:pull%s" % (repository, ",push" if writes else "")
            raise Refused(401, "UNAUTHORIZED",
                          WWW_Authenticate='Bearer realm="https://%s/token",service="%s",scope="%s"' % (host, host, scope))
        kind, ref = m[2], m[3]
        if kind == "manifests" and self.command in ("GET", "HEAD"):
            data = manifests.get(ref)
            if data is None:
                raise Refused(404, "MANIFEST_UNKNOWN")
            return self.reply(200, data, Content_Type=MANIFEST, Docker_Content_Digest=digest(data))
        if kind == "manifests" and self.command == "PUT":
            if not re.fullmatch(r"[0-9a-f]{32}", ref):
                raise Refused(400, "TAG_INVALID")
            data = self.body()
            version = self.check(ref, data)
            version["identity"] = identity
            versions.setdefault(ref, []).append(version)
            manifests[ref] = manifests[digest(data)] = data
            with open(os.path.join(root, "versions.json"), "w") as f:
                json.dump(versions, f)
            return self.reply(201, Docker_Content_Digest=digest(data))
        if kind == "blobs" and ref == "uploads/" and self.command == "POST":
            upload = secrets.token_hex(16)
            uploads[upload] = identity
            return self.reply(202, Location="https://%s/v2/%s/blobs/uploads/%s?_state=opaque" % (host, repository, upload))
        u = re.fullmatch(r"uploads/([0-9a-f]{32})", ref)
        if kind == "blobs" and u and self.command == "PUT":
            if uploads.pop(u[1], False) is False or query.get("_state") != "opaque":
                raise Refused(404, "BLOB_UPLOAD_UNKNOWN")
            data = self.body()
            if query.get("digest") != digest(data):
                raise Refused(400, "DIGEST_INVALID")
            blobs[digest(data)] = data
            with open(os.path.join(root, "blobs", digest(data)[7:]), "wb") as f:
                f.write(data)
            return self.reply(201, Docker_Content_Digest=digest(data))
        if kind == "blobs" and re.fullmatch(r"sha256:[0-9a-f]{64}", ref) and self.command in ("GET", "HEAD"):
            if ref not in blobs:
                raise Refused(404, "BLOB_UNKNOWN")
            return self.reply(200, blobs[ref], Docker_Content_Digest=ref)
        raise Refused(404, "UNSUPPORTED")

    def check(self, tag, data):
        try:
            doc = json.loads(data)
            config, layers, notes = doc["config"], doc["layers"], doc["annotations"]
        except (ValueError, KeyError, TypeError):
            raise Refused(400, "MANIFEST_INVALID")
        empty = {"mediaType": EMPTY, "digest": digest(b"{}"), "size": 2}
        layer = layers[0] if isinstance(layers, list) and len(layers) == 1 else {}
        previous = versions.get(tag, [])
        seq = previous[-1]["seq"] + 1 if previous else 1
        if set(doc) != {"schemaVersion", "mediaType", "artifactType", "config", "layers", "annotations"} or \
                doc["schemaVersion"] != 2 or doc["mediaType"] != MANIFEST or \
                doc["artifactType"] != "application/vnd.fleetmgr.delivery.v1" or config != empty or \
                set(layer) != {"mediaType", "digest", "size"} or layer["mediaType"] != LAYER or \
                set(notes) != ANNOTATIONS or \
                not re.fullmatch(r"[0-9a-f]{64}", notes["dev.fleetmgr.content-id"]) or \
                not re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", notes["dev.fleetmgr.manifest-time"]) or \
                notes["dev.fleetmgr.seq"] != str(seq):
            raise Refused(400, "MANIFEST_INVALID")
        blob = blobs.get(layer["digest"])
        if digest(b"{}") not in blobs or blob is None or len(blob) != layer["size"] or \
                not blob.startswith(b"age-encryption.org/v1\n"):
            raise Refused(400, "MANIFEST_BLOB_UNKNOWN")
        return {"seq": seq, "layer": layer["digest"][7:], "content_id": notes["dev.fleetmgr.content-id"],
                "manifest_time": notes["dev.fleetmgr.manifest-time"], "size": layer["size"], "annotations": notes}

    do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = do_PATCH = serve


server = ThreadingHTTPServer(("127.0.0.1", 0), Registry)
with open(portfile, "w") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
