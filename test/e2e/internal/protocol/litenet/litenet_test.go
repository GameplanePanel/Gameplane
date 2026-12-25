package litenet

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"
)

// serve runs a LiteNetLib server that answers the connect request with
// answer, then sends packets, and reports every packet it reads.
func serve(t *testing.T, answer func(request []byte) []byte, packets ...[]byte) (string, <-chan []byte) {
	t.Helper()
	server, err := new(net.ListenConfig).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	seen := make(chan []byte, 64)
	go func() {
		buf := make([]byte, maxDatagram)
		for {
			n, client, err := server.ReadFrom(buf)
			if err != nil {
				return
			}
			packet := bytes.Clone(buf[:n])
			seen <- packet
			if packet[0]&propMask != propConnectRequest {
				continue
			}
			for _, reply := range append([][]byte{answer(packet)}, packets...) {
				if _, err := server.WriteTo(reply, client); err != nil {
					return
				}
			}
		}
	}()
	return server.LocalAddr().String(), seen
}

func accept(request []byte) []byte {
	b := append([]byte{propConnectAccept}, request[5:13]...) // connect time
	return append(b, 1, 0, 0, 0, 0, 0)                       // connection number, reused, peer id
}

func ordered(seq uint16, payload string) []byte {
	b := binary.LittleEndian.AppendUint16([]byte{propChanneled}, seq)
	return append(append(b, reliableOrdered), payload...)
}

func fragment(seq, part, total uint16, payload string) []byte {
	b := binary.LittleEndian.AppendUint16([]byte{propChanneled | fragmentedFlag}, seq)
	b = append(b, reliableOrdered)
	for _, v := range []uint16{7, part, total} {
		b = binary.LittleEndian.AppendUint16(b, v)
	}
	return append(b, payload...)
}

func TestConn_DeliversInOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addr, seen := serve(t, accept,
		ordered(1, "second"), ordered(0, "first"), ordered(0, "first"), // early, then late, then twice
		fragment(3, 1, 2, "ments"), fragment(2, 0, 2, "frag"))

	conn, err := Dial(ctx, addr, []byte("password"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if request := <-seen; !bytes.HasSuffix(request, []byte("password")) {
		t.Errorf("connect request %x does not end with the game's data", request)
	}
	for _, want := range []string{"first", "second", "fragments"} {
		got, err := conn.Receive(ctx)
		if err != nil {
			t.Fatalf("receive %q: %v", want, err)
		}
		if string(got) != want {
			t.Errorf("received %q, want %q", got, want)
		}
	}
	ack := <-seen
	if ack[0] != propAck|1<<5 || len(ack) != channeledHeader+ackBytes {
		t.Errorf("acknowledgement is %x, want type %d of connection 1 with %d bytes", ack, propAck, channeledHeader+ackBytes)
	}
}

func TestDial_Refused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addr, _ := serve(t, func(request []byte) []byte {
		return append(append([]byte{propDisconnect}, request[5:13]...), 0x2a)
	})
	_, err := Dial(ctx, addr, nil)
	var refused *DisconnectError
	if !errors.As(err, &refused) || !errors.Is(err, ErrRejected) || !bytes.Equal(refused.Data, []byte{0x2a}) {
		t.Fatalf("dial error is %v, want a refusal with data 2a", err)
	}
}

func TestDial_NoAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	addr, _ := serve(t, func([]byte) []byte { return []byte{propPing} })
	if _, err := Dial(ctx, addr, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dial error is %v, want the deadline", err)
	}
}

func TestHandleAck_DropsReceivedPackets(t *testing.T) {
	c := &Conn{pending: []pendingPacket{{seq: 0}, {seq: 1}, {seq: 2}, {seq: 3}}}
	ack := make([]byte, channeledHeader+ackBytes)
	ack[0], ack[1], ack[3] = propAck, 1, reliableOrdered // window starts at 1: packet 0 is done
	ack[channeledHeader] = 1 << 2
	c.handleAck(ack)
	if len(c.pending) != 2 || c.pending[0].seq != 1 || c.pending[1].seq != 3 {
		t.Fatalf("still pending: %+v, want 1 and 3", c.pending)
	}
}

func TestRelative_WrapsAround(t *testing.T) {
	for _, tc := range []struct {
		a, b uint16
		want int
	}{{5, 3, 2}, {3, 5, -2}, {1, maxSequence - 1, 2}, {maxSequence - 1, 1, -2}} {
		if got := relative(tc.a, tc.b); got != tc.want {
			t.Errorf("relative(%d, %d) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
