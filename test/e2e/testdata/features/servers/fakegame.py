# Fake game server: speaks one console protocol, picked by argv[1], and logs
# the commands it receives to /data/commands.log.
import base64, hashlib, http.server, json, os, signal, socket, socketserver
import ssl, struct, sys, threading, time, urllib.parse, zlib

PROTO = sys.argv[1]
PORT = int(sys.argv[2])
PASSWORD = os.environ.get("RCON_PASSWORD", "")
STATE = {"online": ["alpha", "bravo"], "banned": {}, "white": ["carol"], "announced": ""}


def log(line):
    with open("/data/commands.log", "a") as f:
        f.write(line + "\n")


def save():
    time.sleep(8)
    log("saved")


def players(cmd):
    verb, _, arg = cmd.partition(" ")
    if verb == "list":
        return "There are %d of a max of 20 players online: %s" % (len(STATE["online"]), ", ".join(STATE["online"]))
    if verb == "steamlist":
        return json.dumps({"Players": [{"steamId": "76561197960287930"}]})
    if verb in ("kick", "ban") and arg:
        name, _, reason = arg.partition(" ")
        if name in STATE["online"]:
            STATE["online"].remove(name)
        if verb == "ban":
            STATE["banned"][name] = reason
        return "ok"
    if verb == "unban":
        STATE["banned"].pop(arg, None)
        return "ok"
    if verb == "banlist":
        return "\n".join("%s was banned by Rcon: %s" % kv for kv in STATE["banned"].items())
    if verb == "wl":
        action, _, name = arg.partition(" ")
        if action == "add" and name not in STATE["white"]:
            STATE["white"].append(name)
        if action == "remove" and name in STATE["white"]:
            STATE["white"].remove(name)
        return "Whitelisted players: " + ", ".join(STATE["white"])
    return None


def run(cmd):
    out = players(cmd)
    if out is not None:
        return out
    log(cmd)
    if cmd == "quit":
        threading.Thread(target=save).start()
    return "reply-%s:%s" % (PROTO, cmd)


def read_exact(sock, n):
    data = b""
    while len(data) < n:
        chunk = sock.recv(n - len(data))
        if not chunk:
            raise EOFError
        data += chunk
    return data


def source(sock):
    def send(ident, kind, body):
        packet = struct.pack("<ii", ident, kind) + body.encode() + b"\0\0"
        sock.sendall(struct.pack("<i", len(packet)) + packet)

    authed = False
    while True:
        size = struct.unpack("<i", read_exact(sock, 4))[0]
        data = read_exact(sock, size)
        ident, kind = struct.unpack("<ii", data[:8])
        body = data[8:-2].decode()
        if kind == 3:
            authed = body == PASSWORD
            send(ident if authed else -1, 2, "")
        elif kind == 2 and authed:
            send(ident, 0, run(body))


def telnet(sock):
    reader = sock.makefile("rb")
    if reader.readline().decode().rstrip("\r\n") != PASSWORD:
        sock.sendall(b"Password incorrect password\n")
        return
    sock.sendall(b"Logon successful.\n")
    for line in reader:
        sock.sendall((run(line.decode().rstrip("\r\n")) + "\n").encode())


def websocket(sock):
    reader = sock.makefile("rb")
    path = reader.readline().decode().split(" ")[1]
    headers = {}
    while True:
        line = reader.readline().decode().strip()
        if not line:
            break
        name, _, value = line.partition(":")
        headers[name.lower()] = value.strip()
    if urllib.parse.unquote(path[1:]) != PASSWORD:
        sock.sendall(b"HTTP/1.1 401 Unauthorized\r\nContent-Length: 0\r\n\r\n")
        return
    key = headers["sec-websocket-key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
    accept = base64.b64encode(hashlib.sha1(key.encode()).digest()).decode()
    sock.sendall(("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n"
                  "Connection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n" % accept).encode())
    while True:
        first, second = reader.read(2)
        length = second & 0x7F
        if length == 126:
            length = struct.unpack(">H", reader.read(2))[0]
        elif length == 127:
            length = struct.unpack(">Q", reader.read(8))[0]
        mask = reader.read(4)
        data = bytes(b ^ mask[i % 4] for i, b in enumerate(reader.read(length)))
        if first & 0x0F == 8:
            return
        if first & 0x0F != 1:
            continue
        message = json.loads(data)
        out = json.dumps({"Identifier": message["Identifier"], "Message": run(message["Message"])}).encode()
        head = bytes([0x81, len(out)]) if len(out) < 126 else bytes([0x81, 126]) + struct.pack(">H", len(out))
        sock.sendall(head + out)


def nuclearoption(sock):
    while True:
        request = json.loads(read_exact(sock, struct.unpack("<I", read_exact(sock, 4))[0]))
        out = run(" ".join([request["name"]] + (request["arguments"] or []))).encode()
        sock.sendall(struct.pack("<II", 2000, len(out)) + out)


def battleye():
    server = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    server.bind(("127.0.0.1", PORT))
    authed = set()

    def send(addr, kind, payload):
        inner = bytes([0xFF, kind]) + payload
        server.sendto(b"BE" + struct.pack("<I", zlib.crc32(inner)) + inner, addr)

    while True:
        packet, addr = server.recvfrom(65535)
        inner = packet[6:]
        if packet[:2] != b"BE" or struct.unpack("<I", packet[2:6])[0] != zlib.crc32(inner):
            continue
        kind, payload = inner[1], inner[2:]
        if kind == 0:
            ok = payload.decode() == PASSWORD
            if ok:
                authed.add(addr)
            send(addr, 0, bytes([1 if ok else 0]))
        elif kind == 1 and addr in authed:
            cmd = payload[1:].decode()
            send(addr, 1, payload[:1] + (run(cmd).encode() if cmd else b""))


class HTTPGame(http.server.BaseHTTPRequestHandler):
    def reply(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def authorized(self):
        expected = "Bearer " + PASSWORD
        if PROTO == "palworld":
            expected = "Basic " + base64.b64encode(("admin:" + PASSWORD).encode()).decode()
        return self.headers.get("Authorization") == expected

    def do_GET(self):
        if PROTO != "palworld" or not self.authorized():
            return self.reply(401, {})
        if self.path != "/v1/api/info":
            return self.reply(404, {})
        self.reply(200, {"description": "reply-palworld:announced=" + STATE["announced"]})

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
        if PROTO == "satisfactory":
            data = body.get("data", {})
            if body.get("function") == "PasswordLogin":
                if data.get("password") != PASSWORD:
                    return self.reply(401, {})
                return self.reply(200, {"data": {"authenticationToken": "fake-token"}})
            if self.headers.get("Authorization") != "Bearer fake-token":
                return self.reply(401, {})
            return self.reply(200, {"data": {"commandResult": run(data["command"])}})
        if not self.authorized():
            return self.reply(401, {})
        if PROTO == "palworld":
            STATE["announced"] = body.get("message", "")
            return self.reply(200, {})
        self.reply(200, {"output": run(body["command"])})


def serve_http():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", PORT), HTTPGame)
    if PROTO == "satisfactory":
        with open("/tmp/tls.pem", "w") as f:
            f.write(os.environ["TLS_PEM"])
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain("/tmp/tls.pem")
        server.socket = context.wrap_socket(server.socket, server_side=True)
    server.serve_forever()


def serve_tcp(handle):
    class Handler(socketserver.BaseRequestHandler):
        def handle(self):
            try:
                handle(self.request)
            except (EOFError, ValueError, OSError):
                pass

    socketserver.ThreadingTCPServer.daemon_threads = True
    socketserver.ThreadingTCPServer(("127.0.0.1", PORT), Handler).serve_forever()


def stop(*_):
    log("sigterm")
    os._exit(0)


signal.signal(signal.SIGTERM, stop)
if PROTO == "battleye":
    battleye()
elif PROTO in ("source", "telnet", "websocket", "nuclearoption"):
    serve_tcp(globals()[PROTO])
else:
    serve_http()
