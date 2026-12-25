// Package litenet is a minimal client for LiteNetLib 1.x, the reliable UDP
// transport used by several Unity games. It connects, sends on the reliable
// ordered channel and receives every reliable and unreliable message.
//
// The packet layout follows the MIT-licensed LiteNetLib source, tag 1.3.1:
// https://github.com/RevenantX/LiteNetLib
package litenet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"time"
)

// Packet types: the low five bits of the first byte.
const (
	propUnreliable      = 0
	propChanneled       = 1
	propAck             = 2
	propPing            = 3
	propPong            = 4
	propConnectRequest  = 5
	propConnectAccept   = 6
	propDisconnect      = 7
	propMerged          = 12
	propShutdownOK      = 13
	propInvalidProtocol = 15

	propMask       = 0x1f
	fragmentedFlag = 0x80
)

const (
	protocolID = 13 // LiteNetLib 1.x

	channeledHeader = 4 // type, sequence, channel
	fragmentHeader  = 6 // fragment id, part, total
	windowSize      = 64
	ackBytes        = (windowSize-1)/8 + 2 // LiteNetLib sends one spare byte
	maxSequence     = 32768
	maxPayload      = 1000    // fits the smallest MTU LiteNetLib starts with
	maxDatagram     = 65535   // largest UDP datagram
	maxFragments    = 1 << 14 // bounds one reassembled message to about 16 MB

	// The two delivery methods this client reads and acknowledges.
	reliableUnordered = 0
	reliableOrdered   = 2
	channelTypes      = 4

	connectRetry = 500 * time.Millisecond
	resendAfter  = 300 * time.Millisecond
	pollEvery    = 50 * time.Millisecond

	// .NET counts 100 ns ticks from year 1.
	unixEpochTicks = 621355968000000000
)

// ErrRejected reports that the server refused or closed the connection.
var ErrRejected = errors.New("server closed the connection")

// DisconnectError carries the data the server sent with its refusal.
type DisconnectError struct{ Data []byte }

func (e *DisconnectError) Error() string {
	return fmt.Sprintf("%v (data %x)", ErrRejected, e.Data)
}

func (e *DisconnectError) Unwrap() error { return ErrRejected }

// Conn is a connected LiteNetLib peer. It is not safe for concurrent use.
// Acknowledgements and pings are only answered while Receive runs.
type Conn struct {
	udp         net.Conn
	connectTime uint64
	number      byte // connection number, in bits 5-6 of every packet

	localSeq uint16
	pending  []pendingPacket

	inbound map[byte]*inboundChannel
	ready   [][]byte
	buf     []byte
}

type pendingPacket struct {
	seq    uint16
	data   []byte
	sentAt time.Time
}

type inboundChannel struct {
	ordered     bool
	next        uint16 // next sequence to deliver in order
	windowStart uint16 // oldest sequence the acknowledgement covers
	acks        [ackBytes]byte
	held        map[uint16][]byte // packets that arrived early
	fragments   map[uint16]*fragmentSet
}

type fragmentSet struct {
	parts    [][]byte
	received int
}

// Dial connects to addr. data is the connection request payload, which each
// game defines (usually a password written with String).
func Dial(ctx context.Context, addr string, data []byte) (*Conn, error) {
	udp, err := (&net.Dialer{}).DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, fmt.Errorf("litenet: dial: %w", err)
	}
	c := &Conn{
		udp:         udp,
		connectTime: ticks(time.Now()),
		inbound:     map[byte]*inboundChannel{},
		buf:         make([]byte, maxDatagram),
	}
	if err := c.connect(ctx, data); err != nil {
		_ = udp.Close()
		return nil, err
	}
	return c, nil
}

func (c *Conn) connect(ctx context.Context, data []byte) error {
	request, err := c.connectRequest(data)
	if err != nil {
		return err
	}
	for {
		if _, err := c.udp.Write(request); err != nil {
			return fmt.Errorf("litenet: send connect request: %w", err)
		}
		resendAt := time.Now().Add(connectRetry)
		for time.Now().Before(resendAt) {
			packet, err := c.read(resendAt)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("litenet: no answer to the connect request: %w", err)
			}
			if packet == nil {
				continue
			}
			switch packet[0] & propMask {
			case propConnectAccept:
				if len(packet) != 15 || binary.LittleEndian.Uint64(packet[1:]) != c.connectTime {
					continue
				}
				c.number = packet[9] & 0x03
				return nil
			case propDisconnect:
				return disconnected(packet)
			case propInvalidProtocol:
				return fmt.Errorf("%w: it uses another LiteNetLib protocol than %d", ErrRejected, protocolID)
			}
		}
	}
}

// connectRequest builds: type, protocol id, connect time, peer id, address
// length, server address as a .NET SocketAddress, then the game's own data.
func (c *Conn) connectRequest(data []byte) ([]byte, error) {
	remote, ok := c.udp.RemoteAddr().(*net.UDPAddr)
	if !ok {
		return nil, fmt.Errorf("litenet: unexpected address type %T", c.udp.RemoteAddr())
	}
	address := remote.AddrPort()
	ip := address.Addr().Unmap()

	socketAddress := make([]byte, 16)
	if ip.Is4() {
		binary.LittleEndian.PutUint16(socketAddress, 2) // AF_INET
		copy(socketAddress[4:], ip.AsSlice())
	} else {
		socketAddress = make([]byte, 28)
		binary.LittleEndian.PutUint16(socketAddress, 23) // AF_INET6 in .NET
		copy(socketAddress[8:], ip.AsSlice())
	}
	binary.BigEndian.PutUint16(socketAddress[2:], address.Port())

	b := []byte{propConnectRequest}
	b = binary.LittleEndian.AppendUint32(b, protocolID)
	b = binary.LittleEndian.AppendUint64(b, c.connectTime)
	b = binary.LittleEndian.AppendUint32(b, 0) // local peer id
	b = append(b, byte(len(socketAddress)&math.MaxUint8))
	b = append(b, socketAddress...)
	return append(b, data...), nil
}

// Send queues one message on the reliable ordered channel. It must fit one
// packet, which is enough for a login.
func (c *Conn) Send(message []byte) error {
	if len(message) > maxPayload {
		return fmt.Errorf("litenet: message of %d bytes exceeds %d", len(message), maxPayload)
	}
	if len(c.pending) >= windowSize {
		return errors.New("litenet: too many unacknowledged messages")
	}
	packet := []byte{c.header(propChanneled)}
	packet = binary.LittleEndian.AppendUint16(packet, c.localSeq)
	packet = append(packet, reliableOrdered)
	packet = append(packet, message...)
	c.pending = append(c.pending, pendingPacket{seq: c.localSeq, data: packet, sentAt: time.Now()})
	c.localSeq = (c.localSeq + 1) % maxSequence
	return c.write(packet)
}

// Receive returns the next message from the server, answering pings and
// acknowledging packets while it waits.
func (c *Conn) Receive(ctx context.Context) ([]byte, error) {
	for len(c.ready) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("litenet: waiting for a message: %w", err)
		}
		if err := c.resend(); err != nil {
			return nil, err
		}
		packet, err := c.read(time.Now().Add(pollEvery))
		if err != nil {
			return nil, err
		}
		if packet == nil {
			continue
		}
		if err := c.handle(packet); err != nil {
			return nil, err
		}
	}
	message := c.ready[0]
	c.ready = c.ready[1:]
	return message, nil
}

// Close tells the server that the client left and releases the socket.
func (c *Conn) Close() error {
	packet := binary.LittleEndian.AppendUint64([]byte{c.header(propDisconnect)}, c.connectTime)
	sendErr := c.write(packet)
	return errors.Join(sendErr, c.udp.Close())
}

func (c *Conn) header(property byte) byte { return property | c.number<<5 }

func (c *Conn) write(packet []byte) error {
	if _, err := c.udp.Write(packet); err != nil {
		return fmt.Errorf("litenet: send: %w", err)
	}
	return nil
}

// read returns one datagram, or nil when none arrived before the deadline.
func (c *Conn) read(deadline time.Time) ([]byte, error) {
	if err := c.udp.SetReadDeadline(deadline); err != nil {
		return nil, fmt.Errorf("litenet: set deadline: %w", err)
	}
	n, err := c.udp.Read(c.buf)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("litenet: receive: %w", err)
	}
	if n == 0 {
		return nil, nil
	}
	return slices.Clone(c.buf[:n]), nil
}

func (c *Conn) resend() error {
	now := time.Now()
	for i := range c.pending {
		if now.Sub(c.pending[i].sentAt) < resendAfter {
			continue
		}
		c.pending[i].sentAt = now
		if err := c.write(c.pending[i].data); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) handle(packet []byte) error {
	switch packet[0] & propMask {
	case propMerged:
		return c.handleMerged(packet[1:])
	case propUnreliable:
		c.ready = append(c.ready, packet[1:])
	case propChanneled:
		return c.handleChanneled(packet)
	case propAck:
		c.handleAck(packet)
	case propPing:
		if len(packet) < 3 {
			return nil
		}
		pong := append([]byte{c.header(propPong)}, packet[1:3]...)
		return c.write(binary.LittleEndian.AppendUint64(pong, ticks(time.Now())))
	case propDisconnect:
		_ = c.write([]byte{c.header(propShutdownOK)})
		return disconnected(packet)
	}
	// Everything else (MTU probes, late connect answers) needs no reply.
	return nil
}

// handleMerged splits a datagram that carries several packets, each behind a
// two-byte length.
func (c *Conn) handleMerged(b []byte) error {
	for len(b) > 2 {
		size := int(binary.LittleEndian.Uint16(b))
		b = b[2:]
		if size == 0 || size > len(b) {
			return nil
		}
		if err := c.handle(b[:size]); err != nil {
			return err
		}
		b = b[size:]
	}
	return nil
}

// handleAck drops the sent packets that the server has. The packet is a
// window start plus one bit for each slot of the window.
func (c *Conn) handleAck(packet []byte) {
	if len(packet) != channeledHeader+ackBytes || packet[3] != reliableOrdered {
		return
	}
	start := binary.LittleEndian.Uint16(packet[1:])
	bits := packet[channeledHeader:]
	c.pending = slices.DeleteFunc(c.pending, func(p pendingPacket) bool {
		distance := relative(p.seq, start)
		if distance < 0 {
			return true // the window moved past it, so it was received
		}
		slot := p.seq % windowSize
		return distance < windowSize && bits[slot/8]&(1<<(slot%8)) != 0
	})
}

func (c *Conn) handleChanneled(packet []byte) error {
	if len(packet) < channeledHeader {
		return nil
	}
	seq, id := binary.LittleEndian.Uint16(packet[1:]), packet[3]
	method := id % channelTypes
	if method != reliableOrdered && method != reliableUnordered {
		c.ready = append(c.ready, packet[channeledHeader:]) // sequenced: the newest counts
		return nil
	}
	ch := c.inbound[id]
	if ch == nil {
		ch = &inboundChannel{
			ordered:   method == reliableOrdered,
			held:      map[uint16][]byte{},
			fragments: map[uint16]*fragmentSet{},
		}
		c.inbound[id] = ch
	}
	fresh, ack := ch.accept(seq)
	if fresh {
		c.ready = append(c.ready, ch.deliver(seq, packet)...)
	}
	if !ack {
		return nil
	}
	reply := []byte{c.header(propAck)}
	reply = binary.LittleEndian.AppendUint16(reply, ch.windowStart)
	reply = append(reply, id)
	return c.write(append(reply, ch.acks[:]...))
}

// accept records seq in the acknowledgement window. fresh is false for a
// duplicate; ack is false for a packet too old or too new to acknowledge.
func (ch *inboundChannel) accept(seq uint16) (fresh, ack bool) {
	distance := relative(seq, ch.windowStart)
	if seq >= maxSequence || distance < 0 || distance >= 2*windowSize || relative(seq, ch.next) > windowSize {
		return false, false
	}
	for ; distance >= windowSize; distance-- {
		slot := ch.windowStart % windowSize
		ch.acks[slot/8] &^= 1 << (slot % 8)
		ch.windowStart = (ch.windowStart + 1) % maxSequence
	}
	slot := seq % windowSize
	if ch.acks[slot/8]&(1<<(slot%8)) != 0 {
		return false, true
	}
	ch.acks[slot/8] |= 1 << (slot % 8)
	return true, true
}

// deliver returns the messages that packet completes.
func (ch *inboundChannel) deliver(seq uint16, packet []byte) [][]byte {
	var out [][]byte
	add := func(p []byte) {
		if message := ch.assemble(p); message != nil {
			out = append(out, message)
		}
	}
	if !ch.ordered {
		add(packet)
	}
	ch.held[seq] = packet
	for {
		p, ok := ch.held[ch.next]
		if !ok {
			return out
		}
		delete(ch.held, ch.next)
		ch.next = (ch.next + 1) % maxSequence
		if ch.ordered {
			add(p)
		}
	}
}

// assemble returns the payload of a whole packet, or of the last missing
// fragment's message. It returns nil while fragments are missing.
func (ch *inboundChannel) assemble(packet []byte) []byte {
	if packet[0]&fragmentedFlag == 0 {
		return packet[channeledHeader:]
	}
	if len(packet) < channeledHeader+fragmentHeader {
		return nil
	}
	id := binary.LittleEndian.Uint16(packet[4:])
	part := int(binary.LittleEndian.Uint16(packet[6:]))
	total := int(binary.LittleEndian.Uint16(packet[8:]))
	set := ch.fragments[id]
	if set == nil {
		if total == 0 || total > maxFragments {
			return nil
		}
		set = &fragmentSet{parts: make([][]byte, total)}
		ch.fragments[id] = set
	}
	if part >= len(set.parts) || set.parts[part] != nil {
		return nil
	}
	set.parts[part] = packet[channeledHeader+fragmentHeader:]
	set.received++
	if set.received < len(set.parts) {
		return nil
	}
	delete(ch.fragments, id)
	return slices.Concat(set.parts...)
}

// relative is the signed distance from b to a on the sequence ring.
func relative(a, b uint16) int {
	return (int(a)-int(b)+maxSequence+maxSequence/2)%maxSequence - maxSequence/2
}

func disconnected(packet []byte) error {
	if len(packet) <= 9 {
		return &DisconnectError{}
	}
	return &DisconnectError{Data: packet[9:]}
}

func ticks(t time.Time) uint64 { return uint64(t.UnixNano()/100 + unixEpochTicks) }
