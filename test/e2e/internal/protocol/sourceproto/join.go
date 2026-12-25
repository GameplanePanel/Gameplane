package sourceproto

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
)

// Engine is the variant of Source 1 that a game runs on. The variants differ
// in the login request, the packet header and the message numbers.
type Engine int

// Known variants.
const (
	Source2013 Engine = iota // Team Fortress 2
	GarrysMod                // Source 2013 with an extra header byte
	Left4Dead2
)

// Join enters a Source 1 server that runs with sv_lan 1, which accepts a
// client without a Steam ticket, and waits for the server info: the map and
// player slots that the server only sends to a connected client.
//
// The packet layout was learned from the MIT-licensed
// https://github.com/Leystryku/leysourceengineclient and checked against a
// real server of each game.
//
// version is the game version that the server reports in A2S_INFO.
func Join(ctx context.Context, engine Engine, addr, name, version string) (*ServerInfo, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, fmt.Errorf("source: dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	c := &joinClient{conn: conn, engine: engine, messages: engine.messages(), outSeq: 1}

	challenge, err := c.requestChallenge(ctx)
	if err != nil {
		return nil, err
	}
	request, err := connectRequest(engine, challenge, name, version)
	if err != nil {
		return nil, err
	}
	if err := c.logIn(ctx, request); err != nil {
		return nil, err
	}
	defer func() { _ = c.send(new(bitWriter).uint(netDisconnect, messageTypeBits).string("bye")) }()
	return c.waitForServerInfo(ctx)
}

// ServerInfo is what the server tells a connected client about the game.
type ServerInfo struct {
	Map        string
	MaxPlayers byte
	GameDir    string
}

// ErrRejected reports that the server refused the client.
var ErrRejected = errors.New("source: server rejected the client")

const (
	joinProtocol  = 24 // Source 1 network protocol since 2013
	authSteam     = 3
	clientToken   = 2729496039 // sent by every client; its meaning is unknown
	pktAccepted   = 'B'
	ticketSize    = 242 // Steam id plus ticket; ignored with sv_lan 1
	anyIndividual = 76561198000000001

	readTimeout   = 500 * time.Millisecond
	messageBuffer = 4096
)

// Packets of a connected client.
const (
	packetHeader  = 11 // two sequence numbers, flags, checksum
	flagReliable  = 1 << 0
	flagChoked    = 1 << 4
	flagChallenge = 1 << 5
	minPayload    = 16
	streams       = 2
	fragmentSize  = 256
	fileSizeBits  = 26
	fragmentBits  = fileSizeBits - 8
	maxStream     = 1 << 22
)

// compressedHeader takes the place of the sequence number when the rest of
// the datagram is a compressed packet.
const compressedHeader = 0xfffffffd

// Messages inside a packet.
const (
	messageTypeBits = 6

	netNop        = 0
	netDisconnect = 1
	svcServerInfo = 8

	signonConnected = 2
)

// messageNumbers are the message types that depend on the engine.
type messageNumbers struct {
	tick, stringCmd, setConVar, signonState, print uint64
}

func (e Engine) messages() messageNumbers {
	if e == Left4Dead2 {
		return messageNumbers{tick: 4, stringCmd: 5, setConVar: 6, signonState: 7, print: 16}
	}
	return messageNumbers{tick: 3, stringCmd: 4, setConVar: 5, signonState: 6, print: 7}
}

type joinClient struct {
	conn          net.Conn
	engine        Engine
	messages      messageNumbers
	outSeq, inSeq uint32
	reliableState byte // one bit for each of the 8 sub channels, flipped to acknowledge
	receiving     [streams]*transfer
}

// transfer is a message that arrives in fragments.
type transfer struct {
	compressed bool
	file       bool
	data       []byte
	received   int
}

func (c *joinClient) requestChallenge(ctx context.Context) (uint32, error) {
	request := []byte{0xff, 0xff, 0xff, 0xff, pktChallengeReq}
	at := 9 // behind the type and a magic number
	if c.engine == Left4Dead2 {
		request = append(request, "connect0x00000000\x00"...)
		at = 5
	} else {
		request = append(request, "\x00\x00\x00\x000000000000\x00"...)
	}
	reply, err := c.ask(ctx, request, pktChallengeResp)
	if err != nil {
		return 0, fmt.Errorf("source: get challenge: %w", err)
	}
	if len(reply) < at+4 {
		return 0, fmt.Errorf("source: challenge reply of %d bytes is too short", len(reply))
	}
	return binary.LittleEndian.Uint32(reply[at:]), nil
}

func connectRequest(engine Engine, challenge uint32, name, version string) ([]byte, error) {
	if engine == Left4Dead2 {
		return connectRequestLeft4Dead2(challenge, name, version)
	}
	b := []byte{0xff, 0xff, 0xff, 0xff, pktConnectReq}
	for _, v := range []uint32{joinProtocol, authSteam, challenge, 0, clientToken} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	for _, s := range []string{name, "", version} { // the empty string is the password
		b = append(append(b, s...), 0)
	}
	b = binary.LittleEndian.AppendUint16(b, ticketSize)
	b = binary.LittleEndian.AppendUint64(b, anyIndividual)
	return append(b, make([]byte, ticketSize-8)...), nil
}

// connectRequestLeft4Dead2 builds the login of Left 4 Dead 2. Its protocol
// number is the game version without the dots.
func connectRequestLeft4Dead2(challenge uint32, name, version string) ([]byte, error) {
	protocol, err := strconv.ParseUint(strings.ReplaceAll(version, ".", ""), 10, 32)
	if err != nil {
		return nil, fmt.Errorf("source: game version %q: %w", version, err)
	}
	w := new(bitWriter)
	w.uint(connlessHeader, 32).uint(uint64(pktConnectReq), 8).uint(protocol, 32).uint(authSteam, 32).uint(uint64(challenge), 32)
	w.string(name).string("") // the empty string is the password
	w.uint(0, 8)              // extra split screen players
	w.uint(0, 1)              // low violence
	w.uint(0, 64)             // lobby
	w.uint(ticketSize, 16).uint(anyIndividual, 64)
	for range ticketSize - 8 {
		w.uint(0, 8)
	}
	return w.b, nil
}

func (c *joinClient) logIn(ctx context.Context, request []byte) error {
	if _, err := c.ask(ctx, request, pktAccepted); err != nil {
		return fmt.Errorf("source: connect: %w", err)
	}
	return nil
}

// ask sends a connectionless request until a reply of the wanted type arrives.
func (c *joinClient) ask(ctx context.Context, request []byte, want byte) ([]byte, error) {
	for {
		if _, err := c.conn.Write(request); err != nil {
			return nil, fmt.Errorf("send: %w", err)
		}
		reply, err := c.read(ctx)
		if err != nil {
			return nil, err
		}
		if len(reply) < 5 || binary.LittleEndian.Uint32(reply) != connlessHeader {
			continue
		}
		switch reply[4] {
		case want:
			return reply, nil
		case pktRejectVersion: // sent for every kind of refusal
			r := &bitReader{b: reply, pos: 9 * 8} // behind the type and our own challenge
			if c.engine == Left4Dead2 {
				r.pos = 5 * 8
			}
			return nil, fmt.Errorf("%w: %s", ErrRejected, r.string())
		}
	}
}

// read returns one datagram, or nil when none arrived in time.
func (c *joinClient) read(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("no answer: %w", err)
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
		return nil, fmt.Errorf("set deadline: %w", err)
	}
	buf := make([]byte, messageBuffer)
	n, err := c.conn.Read(buf)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("receive: %w", err)
	}
	return buf[:n], nil
}

func (c *joinClient) waitForServerInfo(ctx context.Context) (*ServerInfo, error) {
	// Tell the server that the connection stands. It answers with its info.
	connected := new(bitWriter).uint(c.messages.signonState, messageTypeBits).uint(signonConnected, 8).uint(0xffffffff, 32)
	if c.engine == Left4Dead2 {
		connected.uint(0, 32).uint(0, 32).uint(0, 32) // players, their ids, map name: all empty
	}
	if err := c.send(connected); err != nil {
		return nil, err
	}
	for {
		packet, err := c.read(ctx)
		if err != nil {
			return nil, fmt.Errorf("source: wait for server info: %w", err)
		}
		if len(packet) > 4 && binary.LittleEndian.Uint32(packet) == compressedHeader {
			if packet, err = decompress(packet[4:]); err != nil {
				return nil, err
			}
		}
		// Other negative sequence numbers mark connectionless and split
		// packets. The server info arrives before the first split packet.
		if len(packet) >= 4 && binary.LittleEndian.Uint32(packet) <= math.MaxInt32 {
			info, err := c.handle(packet)
			if info != nil || err != nil {
				return info, err
			}
		}
		if err := c.send(new(bitWriter)); err != nil { // acknowledges the packet
			return nil, err
		}
	}
}

// send writes one unreliable packet.
func (c *joinClient) send(messages *bitWriter) error {
	payload := []byte{c.reliableState}
	if c.engine == GarrysMod {
		payload = append(payload, 0)
	}
	payload = append(payload, messages.b...)
	for len(payload) < minPayload {
		payload = append(payload, netNop)
	}
	packet := binary.LittleEndian.AppendUint32(nil, c.outSeq)
	packet = binary.LittleEndian.AppendUint32(packet, c.inSeq)
	packet = append(packet, 0) // flags
	packet = binary.LittleEndian.AppendUint16(packet, checksum(payload))
	c.outSeq++
	if _, err := c.conn.Write(append(packet, payload...)); err != nil {
		return fmt.Errorf("source: send: %w", err)
	}
	return nil
}

// checksum folds a CRC-32 into 16 bits.
func checksum(b []byte) uint16 {
	sum := crc32.ChecksumIEEE(b)
	return uint16((sum ^ sum>>16) & math.MaxUint16)
}

func (c *joinClient) handle(packet []byte) (*ServerInfo, error) {
	if len(packet) < packetHeader || binary.LittleEndian.Uint16(packet[9:]) != checksum(packet[packetHeader:]) {
		return nil, nil // damaged: the server sends it again
	}
	r := &bitReader{b: packet}
	seq := r.uint32()
	r.uint(32) // the last packet of ours that the server has
	flags := r.uint(8)
	r.uint(16) // checksum
	if seq <= c.inSeq {
		return nil, nil // a copy, or older than what we have
	}
	c.inSeq = seq
	r.uint(8) // the server's reliable state
	if c.engine == GarrysMod {
		r.uint(8) // always zero
	}
	if flags&flagChoked != 0 {
		r.uint(8)
	}
	if flags&flagChallenge != 0 && c.engine != Left4Dead2 { // there: number of unused bits at the end
		r.uint(32)
	}
	if flags&flagReliable != 0 {
		subChannel := r.uint(3)
		for i := range c.receiving {
			if r.uint(1) == 0 {
				continue
			}
			message, started, err := c.readFragments(r, i)
			if err != nil {
				return nil, err
			}
			if !started {
				return nil, nil // without our acknowledgement the server sends it again
			}
			if info, err := c.findServerInfo(message); info != nil || err != nil {
				return info, err
			}
		}
		c.reliableState ^= 1 << subChannel
	}
	return c.findServerInfo(r.rest())
}

// readFragments reads the part of a reliable stream in this packet. It returns
// the message once it is whole. started is false when the packet with the start
// of the message is still missing.
func (c *joinClient) readFragments(r *bitReader, stream int) (message []byte, started bool, err error) {
	t := c.receiving[stream]
	offset, length := 0, 0
	single := r.uint(1) == 0
	if !single {
		offset = r.int(fragmentBits) * fragmentSize
		length = r.int(3) * fragmentSize
	}
	if offset == 0 {
		t = &transfer{}
		if !single && r.uint(1) == 1 {
			t.file = true
			r.uint(32) // transfer id
			r.string() // file name
		}
		if r.uint(1) == 1 {
			t.compressed = true
			r.uint(fileSizeBits) // size after decompression
		}
		size := 0
		if single {
			size = r.varUint()
			length = size
		} else {
			size = r.int(fileSizeBits)
		}
		if size > maxStream {
			return nil, false, fmt.Errorf("source: server announces a message of %d bytes", size)
		}
		t.data = make([]byte, size)
		c.receiving[stream] = t
	}
	if t == nil {
		return nil, false, nil
	}
	if offset > len(t.data) {
		return nil, false, errors.New("source: fragment is outside its message")
	}
	end := min(offset+length, len(t.data))
	for i := offset; i < end; i++ {
		t.data[i] = r.byte()
	}
	if r.err != nil {
		return nil, false, fmt.Errorf("source: read fragment: %w", r.err)
	}
	if t.received += end - offset; t.received < len(t.data) {
		return nil, true, nil
	}
	c.receiving[stream] = nil
	if t.file {
		return nil, true, nil
	}
	if t.compressed {
		message, err = decompress(t.data)
		return message, true, err
	}
	return t.data, true, nil
}

// findServerInfo reads messages up to the server info. Messages this client
// does not know end the search, because their length is unknown.
func (c *joinClient) findServerInfo(b []byte) (*ServerInfo, error) {
	r := &bitReader{b: b}
	for r.left() >= messageTypeBits {
		switch r.uint(messageTypeBits) {
		case netNop:
		case netDisconnect:
			return nil, fmt.Errorf("%w: %s", ErrRejected, r.string())
		case c.messages.tick:
			r.uint(64)
		case c.messages.stringCmd, c.messages.print:
			r.string()
		case c.messages.setConVar:
			for range 2 * r.uint(8) {
				r.string()
			}
		case svcServerInfo:
			return c.readServerInfo(r)
		default:
			return nil, nil
		}
	}
	return nil, nil
}

func (c *joinClient) readServerInfo(r *bitReader) (*ServerInfo, error) {
	r.uint(16) // protocol
	r.uint(32) // number of maps played
	if c.engine == Left4Dead2 {
		r.uint(3)  // SourceTV, dedicated, unknown
		r.uint(64) // checksums, not told apart
		r.uint(48) // entity classes and the rest of the checksums
	} else {
		r.uint(2)  // SourceTV, dedicated
		r.uint(32) // client library checksum
		r.uint(16) // entity classes
		r.uint(64) // map checksum, first half
		r.uint(64) // second half
	}
	r.uint(8) // our player slot
	info := &ServerInfo{MaxPlayers: r.byte()}
	r.uint(32) // tick interval
	r.uint(8)  // operating system
	info.GameDir = r.string()
	info.Map = r.string()
	if r.err != nil {
		return nil, fmt.Errorf("source: read server info: %w", r.err)
	}
	return info, nil
}
