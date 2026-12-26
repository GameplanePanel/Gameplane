package factorioproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"net"
	"strings"
	"testing"
	"time"
)

var testRelease = Release{
	Version: [3]byte{2, 1, 25}, Build: 88022, CoreChecksum: 1, PrototypeChecksum: 2,
	Mods: []Mod{{Name: "base", Checksum: 3}},
}

const testBlockSize = 100

// fakeServer answers like a Factorio server that offers world and extra.
type fakeServer struct {
	build        uint32
	status       byte
	world, extra []byte
	checksum     uint32
}

func (s fakeServer) start(t *testing.T) string {
	t.Helper()
	conn, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, maxDatagram)
		for {
			n, client, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			for _, reply := range s.answer(bytes.Clone(buf[:n])) {
				if _, err := conn.WriteTo(reply, client); err != nil {
					return
				}
			}
		}
	}()
	return conn.LocalAddr().String()
}

func (s fakeServer) answer(request []byte) [][]byte {
	switch request[0] {
	case msgConnectionRequest:
		b := append([]byte{msgConnectionRequestReply}, testRelease.Version[:]...)
		b = binary.LittleEndian.AppendUint32(b, s.build)
		b = append(b, request[len(request)-4:]...) // client id
		b = binary.LittleEndian.AppendUint32(b, 99)
		return [][]byte{binary.LittleEndian.AppendUint16(b, testBlockSize+blockHeader)}
	case msgConnectionReplyConfirm:
		return append(s.loginAnswer(), s.heartbeat())
	case msgTransferBlockRequest:
		i := int(binary.LittleEndian.Uint32(request[1:]))
		padding := (testBlockSize - len(s.world)%testBlockSize) % testBlockSize
		data := append(append(bytes.Clone(s.world), make([]byte, padding)...), s.extra...)
		block := data[i*testBlockSize : min((i+1)*testBlockSize, len(data))]
		return [][]byte{append(append([]byte{msgTransferBlock}, request[1:5]...), block...)}
	}
	return nil
}

// loginAnswer is split in two fragments, like a real one.
func (s fakeServer) loginAnswer() [][]byte {
	b := append(make([]byte, 4), s.status) // client id, status
	b = appendString(b, "game")
	b = appendString(b, "hash")
	b = appendString(b, "description")
	b = append(b, 0, 1)                // latency, updates per heartbeat
	b = append(b, make([]byte, 12)...) // game id, Steam id
	b = appendString(b, "<server>")
	b = append(b, 0, 0)               // map saving progress, saving peers
	b = append(b, 1, 0)               // one player with peer id 0
	b = appendString(b, "someone")    //
	b = append(b, 1, 50)              // one progress value
	b = append(b, make([]byte, 8)...) // sequence numbers
	b = append(b, 42, 0)              // our peer id
	const kind = msgConnectionAcceptOrDeny | flagFragmented
	return [][]byte{
		append([]byte{kind | flagLastFragment, 5, 0, 1}, b[20:]...),
		append([]byte{kind, 5, 0, 0}, b[:20]...),
	}
}

func (s fakeServer) heartbeat() []byte {
	b := []byte{msgServerHeartbeat, heartbeatHasActions, 0, 0, 0, 0, 1, actionMapReadyForDownload}
	b = binary.LittleEndian.AppendUint64(b, uint64(len(s.world)))
	b = binary.LittleEndian.AppendUint64(b, uint64(len(s.extra)))
	return binary.LittleEndian.AppendUint32(b, s.checksum)
}

func TestJoin(t *testing.T) {
	world, extra := bytes.Repeat([]byte("map"), 1500), []byte("scenario")
	good := fakeServer{
		build: testRelease.Build, world: world, extra: extra,
		checksum: crc32.ChecksumIEEE(append(bytes.Clone(world), extra...)),
	}
	otherBuild, refuses, damaged := good, good, good
	otherBuild.build++
	refuses.status = 4
	damaged.checksum++

	for _, tc := range []struct {
		name    string
		server  fakeServer
		denied  bool
		message string // part of the error; empty for a join
	}{
		{name: "joins", server: good},
		{name: "other build", server: otherBuild, denied: true, message: "build 88023"},
		{name: "refused", server: refuses, denied: true, message: "status 4"},
		{name: "damaged map", server: damaged, message: "checksum"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			got, err := Join(ctx, tc.server.start(t), "bot", testRelease)
			if tc.message == "" {
				if err != nil || got.PeerID != 42 || got.Size != len(world) {
					t.Fatalf("Join = %+v, %v; want peer 42 and %d bytes", got, err, len(world))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.message) || errors.Is(err, ErrDenied) != tc.denied {
				t.Fatalf("Join error is %v, want %q (denied: %v)", err, tc.message, tc.denied)
			}
		})
	}
}

func TestReader_LongNumbers(t *testing.T) {
	r := &reader{b: []byte{7, 0xff, 1, 0, 0, 1, 0xff, 2, 1}}
	if a, b, c := r.varUint(), r.varUint(), r.varUint16(); a != 7 || b != 1<<24+1 || c != 258 || r.err != nil {
		t.Errorf("read %d, %d, %d, %v", a, b, c, r.err)
	}
	if r.uint32(); r.err == nil {
		t.Error("reading past the end gives no error")
	}
}
