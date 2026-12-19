# A stand-in for the parts of GitHub's API that fleetmgr calls when it
# registers a deploy key. It poses as api.github.com: fleetmgr reaches it as it
# reaches any https:// host, through HTTPS_PROXY, and it answers CONNECT for
# api.github.com:443 alone (anything else is refused), then serves TLS on the
# tunnel with a certificate for that name that the check trusts. Over the
# tunnel, with "Authorization: Bearer test-token" (401 {"message": "Bad
# credentials"} otherwise):
# - GET /repos/OWNER/REPO/keys?page=N&per_page=M: the repository's deploy
#   keys; page 1 holds them all (the check registers fewer than 50), any other
#   page none;
# - POST /repos/OWNER/REPO/keys: adds one, answered 201.
# Anything else is a 404, as is a repository that is not named on the command
# line. Keys are kept per repository, as GitHub keeps them: its type and key
# without the comment, whether it is read-only (false unless the request says
# so), and a key already in use anywhere is refused with a 422. Every request is
# logged, one line each, "METHOD PATH BODY" (never the token), and the keys are
# written to a JSON file after each change.
#
# python3 host-new-github.py CERT KEY PORTFILE LOGFILE KEYSFILE REPOSITORY...
import json
import re
import ssl
import sys
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

cert, key, portfile, logfile, keysfile, *repos = sys.argv[1:]
keys = {r: [] for r in repos}
log = open(logfile, "a", buffering=1)
HOST = "api.github.com"
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(cert, key)


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, doc, **headers):
        out = json.dumps(doc).encode()
        self.send_response(status)
        for name, value in headers.items():
            self.send_header(name.replace("_", "-"), value)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)
        log.write("-> %d\n" % status)

    def do_CONNECT(self):
        host, _, port = self.path.rpartition(":")
        log.write("CONNECT %s\n" % self.path)
        if host != HOST or port != "443":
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
            Handler(conn, self.client_address, self.server)
        finally:
            conn.close()

    def serve(self):
        if not isinstance(self.connection, ssl.SSLSocket):
            return self.reply(400, {"message": "Bad Request"})
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n).decode() if n else ""
        log.write("%s %s %s\n" % (self.command, self.path, body.strip()))
        if self.headers.get("Authorization", "") != "Bearer test-token":
            return self.reply(401, {"message": "Bad credentials"})
        path, _, query = self.path.partition("?")
        m = re.fullmatch(r"/repos/([^/]+/[^/]+)/keys", path)
        if m and m[1] in keys and self.command == "GET":
            page = dict(urllib.parse.parse_qsl(query)).get("page", "1")
            return self.reply(200, keys[m[1]] if page == "1" else [])
        if m and m[1] in keys and self.command == "POST":
            doc = json.loads(body)
            blob = " ".join(doc.get("key", "").split()[:2])
            if not blob or not doc.get("title"):
                return self.reply(422, {"message": "Validation Failed"})
            if any(k["key"] == blob for ks in keys.values() for k in ks):
                return self.reply(422, {"message": "Validation Failed", "errors": [{"message": "key is already in use"}]})
            added = {"id": 1 + sum(len(ks) for ks in keys.values()), "key": blob,
                     "title": doc["title"], "read_only": doc.get("read_only", False), "verified": True}
            keys[m[1]].append(added)
            with open(keysfile, "w") as f:
                json.dump(keys, f)
            return self.reply(201, added)
        self.reply(404, {"message": "Not Found"})

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = serve


server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(portfile, "w") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
