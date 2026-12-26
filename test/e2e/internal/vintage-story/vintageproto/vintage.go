// Package vintageproto is a small client for the Vintage Story join protocol,
// used by the e2e join probe. It goes as far as a player standing in the world.
package vintageproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"

	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/encoding/protowire"
)

// Packets are protobuf messages behind a 4-byte big-endian length. The top bit
// of the length says that the payload is compressed with zstd.
const (
	compressedBit = 1 << 31

	// maxPayload bounds one packet on the wire. The largest packet of a join is
	// the asset list, about 1.5 MB compressed.
	maxPayload = 16 << 20

	// maxBody bounds the decoded bytes kept of one packet. The client reads
	// only small packets; the asset list decodes to about 30 MB and is not one.
	maxBody = 256 << 10
)

// Packet types the client sends, in field 1 of a client packet.
const (
	clientIdentification = 1
	clientRequestJoin    = 11
	clientLoaded         = 26
	clientPlaying        = 29
)

// Packet types the client reads, in field 90 of a server packet. The server
// leaves the field out for its identification.
const (
	serverIdentification = 1
	serverLevelFinalize  = 6
	serverDisconnect     = 9
	serverChunks         = 10
	serverReady          = 73

	serverTypeField = 90
)

// Fields that hold the body of a packet.
const (
	fieldClientIdentification = 2
	fieldClientRequestJoin    = 5
	fieldClientPlaying        = 28

	fieldServerIdentification = 1
	fieldServerDisconnect     = 8
)

// versionProbe is a network version no server runs. The refusal it gets names
// the versions the server does run.
const versionProbe = "0"

// serverVersionRE finds the game and network version in a version refusal:
// `Server: v1.22.8 <font opacity="0.6">(nv: 1.22.6)</font>`.
var serverVersionRE = regexp.MustCompile(`Server: v(\S+) .*\(nv: ([^)\s]+)\)`)

// Version is the pair of versions a server runs. The server refuses a client
// whose Network differs from its own.
type Version struct {
	Game    string
	Network string
}

// DisconnectError is the server refusing or dropping the client.
type DisconnectError struct {
	Reason string
}

func (e *DisconnectError) Error() string {
	return fmt.Sprintf("vintagestory: disconnected by server: %q", e.Reason)
}

// Join joins the server at addr as a new player called name, and returns once
// the server sends terrain. The server does that only for a player it has let
// into the world. The player leaves when Join returns.
//
// The server must not check game accounts: the client has none.
func Join(ctx context.Context, addr, name string) (Version, error) {
	version, err := serverVersion(ctx, addr, name)
	if err != nil {
		return Version{}, err
	}

	c, err := dial(ctx, addr)
	if err != nil {
		return Version{}, err
	}
	defer c.close()

	if err := c.identify(name, version); err != nil {
		return Version{}, err
	}
	body, err := c.await(serverIdentification)
	if err != nil {
		return Version{}, fmt.Errorf("wait for server identification: %w", err)
	}
	if network := stringField(bytesField(body, fieldServerIdentification), 1); network != version.Network {
		return Version{}, fmt.Errorf("vintagestory: server identified with network version %q, want %q", network, version.Network)
	}
	if _, err := c.await(serverReady); err != nil {
		return Version{}, fmt.Errorf("wait for server ready: %w", err)
	}

	language := appendString(nil, 1, "en")
	if err := c.send(clientRequestJoin, fieldClientRequestJoin, language); err != nil {
		return Version{}, err
	}
	if _, err := c.await(serverLevelFinalize); err != nil {
		return Version{}, fmt.Errorf("wait for world data: %w", err)
	}

	if err := c.send(clientLoaded, 0, nil); err != nil {
		return Version{}, err
	}
	if err := c.send(clientPlaying, fieldClientPlaying, nil); err != nil {
		return Version{}, err
	}
	if _, err := c.await(serverChunks); err != nil {
		return Version{}, fmt.Errorf("wait for terrain: %w", err)
	}
	return version, nil
}

// serverVersion asks the server at addr which versions it runs.
func serverVersion(ctx context.Context, addr, name string) (Version, error) {
	c, err := dial(ctx, addr)
	if err != nil {
		return Version{}, err
	}
	defer c.close()

	if err := c.identify(name, Version{Game: versionProbe, Network: versionProbe}); err != nil {
		return Version{}, err
	}
	_, err = c.await(serverIdentification)
	var refused *DisconnectError
	if !errors.As(err, &refused) {
		return Version{}, fmt.Errorf("vintagestory: version probe got no refusal: %w", err)
	}
	m := serverVersionRE.FindStringSubmatch(refused.Reason)
	if m == nil {
		return Version{}, refused
	}
	return Version{Game: m[1], Network: m[2]}, nil
}

// conn is one connection to a server.
type conn struct {
	c    net.Conn
	stop func() bool
}

// dial connects to addr. When ctx ends, every pending read and write fails.
func dial(ctx context.Context, addr string) (*conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("vintagestory: dial %s: %w", addr, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	return &conn{c: c, stop: stop}, nil
}

func (c *conn) close() {
	c.stop()
	_ = c.c.Close()
}

// identify sends the login: who the player is and which version it runs. A
// server that does not check accounts takes any player ID.
func (c *conn) identify(name string, v Version) error {
	var b []byte
	b = appendString(b, 1, v.Network)
	b = appendString(b, 2, name)
	b = appendString(b, 6, name+"-uid")
	b = protowire.AppendTag(b, 7, protowire.VarintType) // view distance in blocks
	b = protowire.AppendVarint(b, 64)
	b = appendString(b, 9, v.Network)
	b = appendString(b, 10, v.Game)
	return c.send(clientIdentification, fieldClientIdentification, b)
}

// send writes one client packet of the given type. A bodyField of 0 sends no
// body.
func (c *conn) send(typ uint64, bodyField protowire.Number, body []byte) error {
	msg := protowire.AppendTag(nil, 1, protowire.VarintType)
	msg = protowire.AppendVarint(msg, typ)
	if bodyField != 0 {
		msg = protowire.AppendTag(msg, bodyField, protowire.BytesType)
		msg = protowire.AppendBytes(msg, body)
	}
	n := len(msg)
	if n > maxPayload {
		return fmt.Errorf("vintagestory: packet type %d of %d bytes is over the %d byte limit", typ, n, maxPayload)
	}
	b := make([]byte, 4, 4+n)
	binary.BigEndian.PutUint32(b, uint32(n))
	b = append(b, msg...)
	if _, err := c.c.Write(b); err != nil {
		return fmt.Errorf("vintagestory: send packet type %d: %w", typ, err)
	}
	return nil
}

// await reads packets until one of type want arrives and returns its body. A
// disconnect ends the wait with a *DisconnectError.
func (c *conn) await(want uint64) ([]byte, error) {
	for {
		typ, body, err := readPacket(c.c)
		if err != nil {
			return nil, err
		}
		if typ == want {
			return body, nil
		}
		if typ == serverDisconnect {
			return nil, &DisconnectError{Reason: stringField(bytesField(body, fieldServerDisconnect), 1)}
		}
	}
}

// readPacket reads one server packet and returns its type and its first
// maxBody decoded bytes.
func readPacket(r io.Reader) (uint64, []byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, fmt.Errorf("vintagestory: read packet length: %w", err)
	}
	length := binary.BigEndian.Uint32(header[:])
	compressed := length&compressedBit != 0
	length &^= compressedBit
	if length > maxPayload {
		return 0, nil, fmt.Errorf("vintagestory: packet of %d bytes is over the %d byte limit", length, maxPayload)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, fmt.Errorf("vintagestory: read packet: %w", err)
	}
	if compressed {
		var err error
		if body, err = decompress(body); err != nil {
			return 0, nil, err
		}
	}
	return packetType(body), body, nil
}

// decompress returns the first maxBody bytes of a zstd payload.
func decompress(b []byte) ([]byte, error) {
	d, err := zstd.NewReader(bytes.NewReader(b), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, fmt.Errorf("vintagestory: open compressed packet: %w", err)
	}
	defer d.Close()
	out, err := io.ReadAll(io.LimitReader(d, maxBody))
	if err != nil {
		return nil, fmt.Errorf("vintagestory: decompress packet: %w", err)
	}
	return out, nil
}

// packetType returns the type of a server packet. The server writes the type
// first, or leaves it out when the packet is its identification.
func packetType(b []byte) uint64 {
	num, typ, n := protowire.ConsumeTag(b)
	if n < 0 || num != serverTypeField || typ != protowire.VarintType {
		return serverIdentification
	}
	v, n := protowire.ConsumeVarint(b[n:])
	if n < 0 {
		return serverIdentification
	}
	return v
}

// bytesField returns the first length-delimited field num of message b, or nil
// when b has none.
func bytesField(b []byte, num protowire.Number) []byte {
	for len(b) > 0 {
		got, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil
		}
		b = b[n:]
		if got == num && typ == protowire.BytesType {
			v, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return nil
			}
			return v
		}
		if n = protowire.ConsumeFieldValue(got, typ, b); n < 0 {
			return nil
		}
		b = b[n:]
	}
	return nil
}

func stringField(b []byte, num protowire.Number) string {
	return string(bytesField(b, num))
}

func appendString(b []byte, num protowire.Number, s string) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}
