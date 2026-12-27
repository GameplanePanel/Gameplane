package sourceproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/snappy"
)

// serverInfo builds the messages a server sends first: a print, then its info.
func serverInfo(engine Engine) []byte {
	w := new(bitWriter).uint(engine.messages().print, messageTypeBits).string("welcome")
	w.uint(svcServerInfo, messageTypeBits)
	skipped := 2 + 32 + 16 + 64 + 64 // flags, checksums, classes
	if engine == Left4Dead2 {
		skipped = 3 + 64 + 48
	}
	for range 16 + 32 + skipped + 8 { // protocol, maps played, ..., player slot
		w.uint(1, 1)
	}
	w.uint(24, 8).uint(0, 32).uint('l', 8)
	return w.string("dir").string("map").b
}

// serverPackets splits a reliable message into packets of two fragments.
func serverPackets(engine Engine, message []byte, compressed bool) [][]byte {
	var packets [][]byte
	const perPacket = 2
	for start := 0; start*fragmentSize < len(message); start += perPacket {
		w := new(bitWriter).uint(0, 8)
		if engine == GarrysMod {
			w.uint(0, 8)
		}
		w.uint(uint64(start/perPacket%8), 3).uint(1, 1) // sub channel, first stream has data
		w.uint(1, 1).uint(uint64(start), fragmentBits).uint(perPacket, 3)
		if start == 0 {
			w.uint(0, 1) // not a file
			if compressed {
				w.uint(1, 1).uint(0, fileSizeBits)
			} else {
				w.uint(0, 1)
			}
			w.uint(uint64(len(message)), fileSizeBits)
		}
		for _, b := range message[start*fragmentSize : min((start+perPacket)*fragmentSize, len(message))] {
			w.uint(uint64(b), 8)
		}
		w.uint(0, 1) // second stream is empty
		packet := binary.LittleEndian.AppendUint32(nil, uint32(len(packets)+1))
		packet = append(packet, 0, 0, 0, 0, flagReliable)
		packet = binary.LittleEndian.AppendUint16(packet, checksum(w.b))
		packets = append(packets, append(packet, w.b...))
	}
	return packets
}

// numbered returns a copy of packet with another sequence number.
func numbered(sequence uint32, packet []byte) []byte {
	return append(binary.LittleEndian.AppendUint32(nil, sequence), packet[4:]...)
}

// serve runs a server that lets the client in, or refuses it, and then sends packets.
func serve(t *testing.T, engine Engine, refusal string, packets [][]byte) string {
	t.Helper()
	conn, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, messageBuffer)
		for {
			n, client, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var replies [][]byte
			switch header := binary.LittleEndian.Uint32(buf); {
			case header == connlessHeader && buf[4] == pktChallengeReq && engine == Left4Dead2:
				replies = [][]byte{[]byte("\xff\xff\xff\xffA\x78\x56\x34\x12\x00\x00\x00\x00")}
			case header == connlessHeader && buf[4] == pktChallengeReq:
				replies = [][]byte{[]byte("\xff\xff\xff\xffAmagi\x78\x56\x34\x12")}
			case header == connlessHeader && !bytes.Contains(buf[:n], []byte("\x78\x56\x34\x12")):
				replies = [][]byte{[]byte("\xff\xff\xff\xff9\x00\x00\x00\x00wrong challenge\x00")}
			case header == connlessHeader && refusal != "":
				replies = [][]byte{[]byte("\xff\xff\xff\xff9\x00\x00\x00\x00" + refusal + "\x00")}
			case header == connlessHeader:
				replies = [][]byte{[]byte("\xff\xff\xff\xffB")}
			case header == 1: // the client says that it is connected
				replies = packets
			}
			for _, reply := range replies {
				if _, err := conn.WriteTo(reply, client); err != nil {
					return
				}
			}
		}
	}()
	return conn.LocalAddr().String()
}

func TestJoin(t *testing.T) {
	long := append(serverInfo(Source2013), make([]byte, 3*fragmentSize)...)
	snap := append([]byte("SNAP"), snappy.Encode(nil, long)...)
	packed := serverPackets(Left4Dead2, serverInfo(Left4Dead2), false)
	// Empty messages first, so that the info is only in the last fragment.
	parts := serverPackets(GarrysMod, append(make([]byte, 9*fragmentSize/2), serverInfo(GarrysMod)...), false)
	packed[0] = append(binary.LittleEndian.AppendUint32(nil, compressedHeader),
		append([]byte("SNAP"), snappy.Encode(nil, packed[0])...)...)

	for _, tc := range []struct {
		name    string
		engine  Engine
		packets [][]byte
	}{
		{"compressed message", Source2013, serverPackets(Source2013, snap, true)},
		{"several fragments", GarrysMod, serverPackets(GarrysMod, long, false)},
		{"late and repeated packets", GarrysMod, [][]byte{
			numbered(1, parts[1]), numbered(2, parts[0]), numbered(3, parts[1]), numbered(3, parts[1]), numbered(4, parts[2]),
		}},
		{"compressed packet", Left4Dead2, packed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			info, err := Join(ctx, tc.engine, serve(t, tc.engine, "", tc.packets), "bot", "2.2.4.3")
			if err != nil {
				t.Fatal(err)
			}
			if *info != (ServerInfo{Map: "map", MaxPlayers: 24, GameDir: "dir"}) {
				t.Errorf("server info is %+v", *info)
			}
		})
	}
}

func TestJoin_Refused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Join(ctx, Source2013, serve(t, Source2013, "server is full", nil), "bot", "1")
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "server is full") {
		t.Fatalf("join error is %v", err)
	}
}

func TestJoin_BadVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Join(ctx, Left4Dead2, serve(t, Left4Dead2, "", nil), "bot", "beta")
	var bad *strconv.NumError
	if !errors.As(err, &bad) || bad.Num != "beta" {
		t.Fatalf("join error is %v, want a version error", err)
	}
}

func TestDecompress(t *testing.T) {
	// "ab", then four bytes from two back, then the end mark.
	lzss := []byte("LZSS\x06\x00\x00\x00\x0cab\x00\x13\x00\x00")
	got, err := decompress(lzss)
	if err != nil || string(got) != "ababab" {
		t.Errorf("LZSS gives %q, %v", got, err)
	}
	for name, b := range map[string][]byte{
		"empty": nil, "unknown format": []byte("ZZZZ1234"), "cut short": lzss[:12],
		"bad reference": []byte("LZSS\x06\x00\x00\x00\x01\x00\x13"), "bad snappy": []byte("SNAP\x04\xff"),
	} {
		if _, err := decompress(b); !errors.Is(err, errDamaged) {
			t.Errorf("%s gives %v", name, err)
		}
	}
}
