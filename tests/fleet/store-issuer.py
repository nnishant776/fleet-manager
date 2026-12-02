#!/usr/bin/env python3
# A stand-in for GitHub's OIDC issuer, for the fleet-store test
# (tests/fleet/store.nix): over HTTPS, with a certificate the store's machine
# trusts, it serves the discovery document and the keys, one RSA key whose
# modulus it is given. store-client mints the tokens with the private key.
#
#   store-issuer.py <cert> <key> <modulus file> <port>
import base64
import http.server
import json
import ssl
import sys

cert, key, modulus_file, port = sys.argv[1], sys.argv[2], sys.argv[3], int(sys.argv[4])
ISSUER = "https://client:%d" % port
n = base64.urlsafe_b64encode(bytes.fromhex(open(modulus_file).read().strip())).rstrip(b"=").decode()

DOCS = {
    "/.well-known/openid-configuration": {"issuer": ISSUER, "jwks_uri": ISSUER + "/keys"},
    "/keys": {"keys": [{"kty": "RSA", "kid": "test-1", "use": "sig", "alg": "RS256", "n": n, "e": "AQAB"}]},
}


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        doc = DOCS.get(self.path)
        if doc is None:
            self.send_error(404)
            return
        body = json.dumps(doc).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Cache-Control", "max-age=3600")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


server = http.server.ThreadingHTTPServer(("", port), Handler)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(cert, key)
server.socket = ctx.wrap_socket(server.socket, server_side=True)
server.serve_forever()
