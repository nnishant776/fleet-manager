# A stand-in for the parts of GitHub's API that gh calls when fleetmgr
# registers a deploy key, answered as a GitHub Enterprise server does, under
# /api/v3/ with GraphQL at /api/graphql:
# - gh auth status: GET /api/v3/, for the token's scopes, and POST
#   /api/graphql, for the signed-in user;
# - gh api repos/OWNER/REPO/keys: GET, the repository's deploy keys;
# - gh repo deploy-key add: POST to the same path, which adds one.
# Anything else is a 404, as is a repository that is not named on the command
# line. Keys are kept per repository, as GitHub keeps them: its type and key
# without the comment, whether it is read-only (false unless the request says
# so), and a key already in use anywhere is refused. Every request is logged,
# one line each, and the keys are written to a JSON file after each change.
#
# python3 host-new-github.py CERT KEY PORTFILE LOGFILE KEYSFILE REPOSITORY...
import json
import re
import ssl
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

cert, key, portfile, logfile, keysfile, *repos = sys.argv[1:]
keys = {r: [] for r in repos}
log = open(logfile, "a", buffering=1)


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

    def serve(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n).decode() if n else ""
        log.write("%s %s %s\n" % (self.command, self.path, body.strip()))
        if not self.headers.get("Authorization", "").endswith(" test-token"):
            return self.reply(401, {"message": "Bad credentials"})
        path = self.path.split("?")[0]
        if self.command == "GET" and path == "/api/v3/":
            return self.reply(200, {}, X_OAuth_Scopes="repo")
        m = re.fullmatch(r"/api/v3/repos/([^/]+/[^/]+)/keys", path)
        if self.command == "POST" and path == "/api/graphql" and "viewer" in body:
            return self.reply(200, {"data": {"viewer": {"login": "tester"}}})
        if m and m[1] in keys and self.command == "GET":
            return self.reply(200, keys[m[1]])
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


server = HTTPServer(("127.0.0.1", 0), Handler)
tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(cert, key)
server.socket = tls.wrap_socket(server.socket, server_side=True)
with open(portfile, "w") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
