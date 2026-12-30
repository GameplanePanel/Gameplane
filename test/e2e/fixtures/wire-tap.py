"""Records what Pods send each other and looks for text anybody could read.

Runs in the network of the node, where all traffic between Pods passes.

    wire-tap.py record <file>    record until <file>.stop exists
    wire-tap.py search <file>    read {"pods": {ip: name}, "needles": {label: text}} from
                                 standard input and print {"links": [...], "readable": [...]}

A link is "from -> to:port" for each port that spoke TLS. "readable" lists
each needle that was seen, and each plain HTTP message, as "what: from -> to:port".
"""
import json
import os
import pickle
import re
import socket
import struct
import sys

HTTP = re.compile(rb"(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|PRI) \S+ HTTP/|HTTP/\d")
LIMIT = 256 << 20
EPHEMERAL = 32768  # the first port Linux gives to the side that connects


def tcp(frame):
    """Returns the addresses, ports and payload of an IPv4 TCP packet."""
    if len(frame) < 40 or frame[0] >> 4 != 4 or frame[9] != 6:
        return None
    header = (frame[0] & 15) * 4
    length = struct.unpack("!H", frame[2:4])[0]
    source, target = struct.unpack("!HH", frame[header:header + 4])
    data = header + (frame[header + 12] >> 4) * 4
    payload = frame[data:length] if length else frame[data:]
    return socket.inet_ntoa(frame[12:16]), source, socket.inet_ntoa(frame[16:20]), target, payload


def record(path):
    # SOCK_DGRAM leaves the link header out, so every interface looks alike.
    tap = socket.socket(socket.AF_PACKET, socket.SOCK_DGRAM, socket.ntohs(0x0800))
    tap.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 64 << 20)
    tap.settimeout(0.5)
    size = 0
    with open(path, "wb") as out:
        print("recording", flush=True)
        while not os.path.exists(path + ".stop"):
            try:
                frame, address = tap.recvfrom(65535)
            except TimeoutError:
                continue
            if address[0] == "lo":
                continue
            packet = tcp(frame)
            if packet and packet[4]:
                pickle.dump(packet, out)
                size += len(packet[4])
                if size > LIMIT:
                    sys.exit("recorded more than expected")
    print("done", flush=True)


def search(path):
    question = json.load(sys.stdin)
    pods = question["pods"]
    needles = {label: text.encode() for label, text in question["needles"].items()}
    links, readable = set(), set()
    # The end of what each side sent, for a text cut in two by a packet's end.
    ends = {}
    keep = 2 * max(map(len, needles.values()), default=1)
    with open(path, "rb") as recorded:
        while True:
            try:
                source, sport, target, tport, payload = pickle.load(recorded)
            except EOFError:
                break
            if source not in pods and target not in pods:
                continue
            link = f"{pods.get(source, 'other')}:{sport} -> {pods.get(target, 'other')}:{tport}"
            # A ServerHello comes from the side that listens.
            if payload[:2] == b"\x16\x03" and payload[5:6] == b"\x02":
                links.add(f"{pods.get(target, 'other')} -> {pods.get(source, 'other')}:{sport}")
            # Encrypted data on a connection from before the recording.
            if payload[:3] == b"\x17\x03\x03" and sport < EPHEMERAL <= tport:
                links.add(f"{pods.get(target, 'other')} -> {pods.get(source, 'other')}:{sport}")
            sent = ends.get((source, sport, target, tport), b"") + payload
            ends[source, sport, target, tport] = sent[-keep:]
            for label, text in needles.items():
                if text in sent:
                    readable.add(f"{label}: {link}")
            if HTTP.match(payload):
                port = sport if payload.startswith(b"HTTP/") else tport
                owner = source if payload.startswith(b"HTTP/") else target
                readable.add(f"plain HTTP: {pods.get(owner, 'other')}:{port}")
    print(json.dumps({"links": sorted(links), "readable": sorted(readable)}))


{"record": record, "search": search}[sys.argv[1]](sys.argv[2])
