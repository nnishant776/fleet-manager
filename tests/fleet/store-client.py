#!/usr/bin/env python3
# The fleet-store test's client (tests/fleet/store.nix): sends the store a
# request as the maintainer (signed with ssh-keygen), as CI (a token), or as
# nobody, and prints each answer as "<status> <body>"; and mints tokens as a
# stand-in for GitHub's issuer would, good ones or ones with chosen claims.
#
#   store-client token [--set claim=value]... [--del claim]... [--exp-in s] [--alg RS256|none|HS256]
#   store-client request [--key k --principal p | --token file] [options] METHOD PATH [FILE]
import argparse
import base64
import hashlib
import hmac
import socket
import json
import secrets
import subprocess
import sys
import time

ISSUER = "https://client:8443"
WORKFLOW = "example-org/inventory/.github/workflows/deliver.yml@refs/heads/main"


def b64url(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def token(a):
    now = int(time.time())
    claims = {
        "iss": ISSUER,
        "aud": "fleet-store:store.example.org",
        "sub": "repo:example-org/inventory:environment:delivery",
        "exp": now + a.exp_in,
        "nbf": now - 60,
        "iat": now,
        "jti": secrets.token_hex(16),
        "repository": "example-org/inventory",
        "repository_id": "1001",
        "repository_owner": "example-org",
        "repository_owner_id": "2002",
        "job_workflow_ref": WORKFLOW,
        "workflow_ref": WORKFLOW,
        "ref": "refs/heads/main",
        "ref_type": "branch",
        "event_name": "schedule",
        "runner_environment": "github-hosted",
        "environment": "delivery",
        "run_id": "77",
        "run_attempt": "1",
    }
    for kv in a.set:
        k, v = kv.split("=", 1)
        claims[k] = v
    for k in a.delete:
        claims.pop(k, None)
    header = {"alg": a.alg, "kid": "test-1", "typ": "JWT"}
    signing_input = b64url(json.dumps(header).encode()) + "." + b64url(json.dumps(claims).encode())
    if a.alg == "RS256":
        sig = subprocess.run(["openssl", "dgst", "-sha256", "-sign", a.key],
                             input=signing_input.encode(), capture_output=True, check=True).stdout
    elif a.alg == "HS256":
        # Keyed with the issuer's public key, the classic confusion.
        pub = subprocess.run(["openssl", "rsa", "-in", a.key, "-pubout"], capture_output=True, check=True).stdout
        sig = hmac.new(pub, signing_input.encode(), hashlib.sha256).digest()
    else:
        sig = b""
    print(signing_input + "." + b64url(sig))


def sign(key, namespace, message):
    out = subprocess.run(["ssh-keygen", "-Y", "sign", "-n", namespace, "-f", key],
                         input=message.encode(), capture_output=True, check=True).stdout.decode()
    return "".join(l for l in out.splitlines() if l and not l.startswith("-----"))


# send makes one request on a connection of its own. A body waits for
# "100 Continue", as curl does with a large one: the store refuses what it
# will not take before it reads the body, and closes the connection.
def send(server, port, method, path, headers, body):
    s = socket.create_connection((server, port), timeout=60)
    f = s.makefile("rb")
    head = [f"{method} {path} HTTP/1.1", f"Host: {server}", f"Content-Length: {len(body)}", "Connection: close"]
    if body:
        head.append("Expect: 100-continue")
    head += [f"{k}: {v}" for k, v in headers.items()]
    s.sendall(("\r\n".join(head) + "\r\n\r\n").encode())
    status, answer = read_response(f)
    if status == 100:
        s.sendall(body)
        status, answer = read_response(f)
    s.close()
    return status, answer


def read_response(f):
    status = int(f.readline().split()[1])
    length = 0
    while True:
        line = f.readline().decode()
        if line in ("\r\n", "\n", ""):
            break
        k, v = line.split(":", 1)
        if k.strip().lower() == "content-length":
            length = int(v)
    return status, f.read(length) if status != 100 else b""


def request(a):
    body = open(a.file, "rb").read() if a.file else b""
    route = a.path.split("/")[2] if a.path.count("/") >= 2 else ""
    body_sha = a.declared_sha or hashlib.sha256(body).hexdigest()
    headers = {}
    if a.ip:
        headers["CF-Connecting-IP"] = a.ip
    if route == "upload":
        fields = [body_sha, a.content_id, a.manifest_time]
        headers["X-Fleet-Content-SHA256"] = body_sha
        headers["X-Fleet-Content-ID"] = a.content_id
        headers["X-Fleet-Manifest-Time"] = a.manifest_time
    elif route == "check":
        fields = [body_sha, "-", "-"]
        headers["X-Fleet-Content-SHA256"] = body_sha
    else:
        fields = ["-", "-", "-"]
    if a.token:
        headers["Authorization"] = "Bearer " + open(a.token).read().strip()
    if a.key:
        t = a.time or time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + a.time_offset))
        nonce = secrets.token_hex(16)
        message = "\n".join(["fleet-store-v1", a.method, a.hostname, a.sign_path or a.path, *fields, t, nonce]) + "\n"
        signature = sign(a.key, a.namespace, message)
        if a.save_signature:
            open(a.save_signature, "w").write(signature)
        headers.update({
            "X-Fleet-Signature": signature,
            "X-Fleet-Principal": a.principal,
            "X-Fleet-Time": t,
            "X-Fleet-Nonce": nonce,
        })
    for _ in range(2 if a.replay else 1):
        status, answer = send(a.server, a.port, a.method, a.path, headers, body)
        print(status, answer.decode().strip())


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(dest="cmd", required=True)
    t = sub.add_parser("token")
    t.add_argument("--key", default="/etc/store-test/jwt.key")
    t.add_argument("--set", action="append", default=[])
    t.add_argument("--del", dest="delete", action="append", default=[])
    t.add_argument("--exp-in", type=int, default=300)
    t.add_argument("--alg", default="RS256", choices=["RS256", "none", "HS256"])
    r = sub.add_parser("request")
    r.add_argument("--server", default="store")
    r.add_argument("--port", type=int, default=8080)
    r.add_argument("--key")
    r.add_argument("--principal", default="maint@example.org")
    r.add_argument("--namespace", default="fleet-store")
    r.add_argument("--hostname", default="store.example.org")
    r.add_argument("--token")
    r.add_argument("--time")
    r.add_argument("--time-offset", type=int, default=0)
    r.add_argument("--sign-path")
    r.add_argument("--declared-sha")
    r.add_argument("--content-id", default="")
    r.add_argument("--manifest-time", default="")
    r.add_argument("--ip")
    r.add_argument("--replay", action="store_true")
    r.add_argument("--save-signature")
    r.add_argument("method")
    r.add_argument("path")
    r.add_argument("file", nargs="?")
    a = p.parse_args()
    token(a) if a.cmd == "token" else request(a)


if __name__ == "__main__":
    main()
