package vintageproto

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/encoding/protowire"
)

const versionRefusal = "Incompatible Server Version.\nYou: v0 <font opacity=\"0.6\">(nv: 0)</font>\n" +
	"Server: v1.22.8 <font opacity=\"0.6\">(nv: 1.22.6)</font>\n\n\nYou would need to install v1.22.8 to join this server"

// serverPacket encodes a server packet of the given type with one body field.
// The server leaves out the type of its identification.
func serverPacket(typ uint64, bodyField protowire.Number, body []byte) []byte {
	var b []byte
	if typ != serverIdentification {
		b = protowire.AppendTag(b, serverTypeField, protowire.VarintType)
		b = protowire.AppendVarint(b, typ)
	}
	b = protowire.AppendTag(b, bodyField, protowire.BytesType)
	return protowire.AppendBytes(b, body)
}

func frame(payload []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload...)
}

// compressedFrame is a frame with a zstd payload.
func compressedFrame(t *testing.T, payload []byte) []byte {
	t.Helper()
	w, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd writer: %v", err)
	}
	defer func() { _ = w.Close() }()
	b := frame(w.EncodeAll(payload, nil))
	b[0] |= 0x80
	return b
}

func disconnect(reason string) []byte {
	return frame(serverPacket(serverDisconnect, fieldServerDisconnect, appendString(nil, 1, reason)))
}

// readClient reads one client packet and returns its type and payload.
func readClient(c net.Conn) (uint64, []byte, error) {
	_, b, err := readPacket(c)
	if err != nil {
		return 0, nil, err
	}
	_, _, n := protowire.ConsumeTag(b)
	typ, _ := protowire.ConsumeVarint(b[n:])
	return typ, b, nil
}

// serve answers each connection like a server that runs 1.22.8 with network
// version 1.22.6: a refusal for another version, session for the right one.
func serve(t *testing.T, session func(net.Conn)) string {
	t.Helper()
	lc := net.ListenConfig{}
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			typ, b, err := readClient(c)
			if err == nil && typ == clientIdentification {
				if stringField(bytesField(b, fieldClientIdentification), 9) == "1.22.6" {
					session(c)
				} else {
					_, _ = c.Write(disconnect(versionRefusal))
				}
			}
			_ = c.Close()
		}
	}()
	return l.Addr().String()
}

func TestJoin(t *testing.T) {
	t.Parallel()
	identification := compressedFrame(t, serverPacket(serverIdentification, fieldServerIdentification, appendString(nil, 1, "1.22.6")))
	// Larger than maxBody once decoded, as the real asset list is.
	assets := compressedFrame(t, serverPacket(19, 19, make([]byte, 4*maxBody)))

	addr := serve(t, func(c net.Conn) {
		_, _ = c.Write(frame(serverPacket(51, 51, nil))) // a packet the client skips
		_, _ = c.Write(identification)
		_, _ = c.Write(frame(serverPacket(serverReady, serverReady, nil)))
		if typ, b, err := readClient(c); err != nil || typ != clientRequestJoin ||
			stringField(bytesField(b, fieldClientRequestJoin), 1) != "en" {
			return
		}
		_, _ = c.Write(assets)
		_, _ = c.Write(frame(serverPacket(serverLevelFinalize, 4, nil)))
		for _, want := range []uint64{clientLoaded, clientPlaying} {
			if typ, _, err := readClient(c); err != nil || typ != want {
				return
			}
		}
		_, _ = c.Write(compressedFrame(t, serverPacket(serverChunks, 9, []byte{1})))
	})

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got, err := Join(ctx, addr, "bot")
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if want := (Version{Game: "1.22.8", Network: "1.22.6"}); got != want {
		t.Errorf("version = %+v, want %+v", got, want)
	}
}

func TestJoinErrors(t *testing.T) {
	t.Parallel()
	identify := func(c net.Conn, network string) {
		_, _ = c.Write(frame(serverPacket(serverIdentification, fieldServerIdentification, appendString(nil, 1, network))))
	}
	tests := []struct {
		name    string
		session func(net.Conn)
		wantErr string
	}{
		{"password", func(c net.Conn) { _, _ = c.Write(disconnect("Password is invalid")) }, "Password is invalid"},
		{"closed", func(net.Conn) {}, "wait for server identification"},
		{"other version", func(c net.Conn) { identify(c, "1.23.0") }, `network version "1.23.0"`},
		{"dropped before ready", func(c net.Conn) { identify(c, "1.22.6") }, "wait for server ready"},
		{"dropped before the world", func(c net.Conn) {
			identify(c, "1.22.6")
			_, _ = c.Write(frame(serverPacket(serverReady, serverReady, nil)))
			_, _, _ = readClient(c)
			_, _ = c.Write(disconnect("kicked"))
		}, "wait for world data"},
		{"packet too large", func(c net.Conn) {
			_, _ = c.Write(binary.BigEndian.AppendUint32(nil, maxPayload+1))
		}, "over the"},
		{"bad compression", func(c net.Conn) {
			_, _ = c.Write([]byte{0x80, 0, 0, 2, 'n', 'o'})
		}, "decompress packet"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			_, err := Join(ctx, serve(t, tt.session), "bot")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Join error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestServerVersionOtherRefusal checks that a refusal without versions, such as
// a ban, reaches the caller as it is.
func TestServerVersionOtherRefusal(t *testing.T) {
	t.Parallel()
	lc := net.ListenConfig{}
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _, _ = readClient(c)
		_, _ = c.Write(disconnect("You are banned"))
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, err = serverVersion(ctx, l.Addr().String(), "bot")
	var refused *DisconnectError
	if !errors.As(err, &refused) || refused.Reason != "You are banned" {
		t.Errorf("serverVersion error = %v, want the ban reason", err)
	}
}
