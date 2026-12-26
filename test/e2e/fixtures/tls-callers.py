"""Tries every certificate in /probe on every target and prints who got in.

Standard input holds the targets as JSON: [{"name", "address", "port", "path"}].
/probe holds <certificate>.crt and <certificate>.key, and ca.crt. The output is
{target: {certificate: outcome}}, where the outcome is an HTTP status, "refused"
when the target ended the TLS handshake, or "error: ..." for anything else. The
certificate "none" stands for a caller without one.
"""
import json
import pathlib
import socket
import ssl
import sys
from concurrent.futures import ThreadPoolExecutor

PROBE = pathlib.Path("/probe")


def attempt(target, certificate):
    # The callers under test are what matters here; whom a caller trusts has
    # tests of its own. The chain is checked, the name is not: targets are
    # dialled by address.
    context = ssl.create_default_context(cafile=PROBE / "ca.crt")
    context.check_hostname = False
    if certificate != "none":
        context.load_cert_chain(PROBE / f"{certificate}.crt", PROBE / f"{certificate}.key")
    try:
        with socket.create_connection((target["address"], target["port"]), timeout=10) as raw:
            with context.wrap_socket(raw) as connection:
                # With TLS 1.3 the client is done before the server has looked
                # at its certificate. Listening first shows the refusal before
                # a request can cross it.
                connection.settimeout(0.7)
                try:
                    if connection.recv(1) == b"":
                        return "error: closed without an alert"
                except TimeoutError:
                    pass
                connection.settimeout(10)
                request = f"GET {target['path']} HTTP/1.1\r\nHost: {target['name']}\r\nConnection: close\r\n\r\n"
                connection.sendall(request.encode())
                status = connection.recv(64).split(b" ")
                return int(status[1]) if len(status) > 1 else "error: no HTTP answer"
    except ssl.SSLError as error:
        if "ALERT" in str(error.reason):
            return "refused"
        return f"error: {error}"
    except OSError as error:
        return f"error: {error}"


def main():
    targets = json.load(sys.stdin)
    certificates = ["none"] + sorted(path.stem for path in PROBE.glob("*.crt") if path.stem != "ca")
    with ThreadPoolExecutor(16) as pool:
        futures = {
            target["name"]: {certificate: pool.submit(attempt, target, certificate) for certificate in certificates}
            for target in targets
        }
        print(json.dumps({name: {c: f.result() for c, f in row.items()} for name, row in futures.items()}))


main()
