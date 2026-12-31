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

REQUEST = re.compile(rb"(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|PRI) [!-~]{1,4096} HTTP/\d")
RESPONSE = re.compile(rb"HTTP/\d(?:\.\d)? \d{3}[ \r]")
LIMIT = 256 << 20
EPHEMERAL = 32768  # the first port Linux gives to the side that connects


def tcp(frame):
    """Returns the addresses, ports, sequence number and payload of an IPv4 TCP packet."""
    if len(frame) < 40 or frame[0] >> 4 != 4 or frame[9] != 6:
        return None
    header = (frame[0] & 15) * 4
    length = struct.unpack("!H", frame[2:4])[0]
    source, target, sequence = struct.unpack("!HHI", frame[header:header + 8])
    data = header + (frame[header + 12] >> 4) * 4
    payload = frame[data:length] if length else frame[data:]
    return socket.inet_ntoa(frame[12:16]), source, socket.inet_ntoa(frame[16:20]), target, sequence, payload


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
            if packet and packet[5]:
                pickle.dump(packet, out)
                size += len(packet[5])
                if size > LIMIT:
                    sys.exit("recorded more than expected")
    print("done", flush=True)


def streams(packets):
    """Puts what one side of a connection sent back in order.

    packets is a list of (sequence number, payload), with repeats, because a
    packet passes several interfaces and may be sent again. Yields each part
    without a gap.
    """
    first = packets[0][0]

    def place(packet):
        # The distance to the first packet, across the end of the numbers.
        return ((packet[0] - first + 2 ** 31) % 2 ** 32, -len(packet[1]))

    end, part = None, []
    for packet in sorted(packets, key=place):
        start, payload = place(packet)[0], packet[1]
        if end is not None and start > end:
            yield b"".join(part)
            part = []
        elif end is not None:
            payload = payload[end - start:]
        if payload:
            part.append(payload)
            end = start + len(packet[1])
    yield b"".join(part)


def search(path):
    question = json.load(sys.stdin)
    pods = question["pods"]
    needles = {label: text.encode() for label, text in question["needles"].items()}
    links, readable = set(), set()
    sent = {}
    with open(path, "rb") as recorded:
        while True:
            try:
                source, sport, target, tport, sequence, payload = pickle.load(recorded)
            except EOFError:
                break
            if source not in pods and target not in pods:
                continue
            # A ServerHello comes from the side that listens.
            if payload[:2] == b"\x16\x03" and payload[5:6] == b"\x02":
                links.add(f"{pods.get(target, 'other')} -> {pods.get(source, 'other')}:{sport}")
            # Encrypted data on a connection from before the recording.
            if payload[:3] == b"\x17\x03\x03" and sport < EPHEMERAL <= tport:
                links.add(f"{pods.get(target, 'other')} -> {pods.get(source, 'other')}:{sport}")
            sent.setdefault((source, sport, target, tport), []).append((sequence, payload))
    for (source, sport, target, tport), packets in sent.items():
        link = f"{pods.get(source, 'other')}:{sport} -> {pods.get(target, 'other')}:{tport}"
        for part in streams(packets):
            for label, text in needles.items():
                if text in part:
                    readable.add(f"{label}: {link}")
            if REQUEST.search(part):
                readable.add(f"plain HTTP: {pods.get(target, 'other')}:{tport}")
            if RESPONSE.search(part):
                readable.add(f"plain HTTP: {pods.get(source, 'other')}:{sport}")
    print(json.dumps({"links": sorted(links), "readable": sorted(readable)}))


{"record": record, "search": search}[sys.argv[1]](sys.argv[2])
