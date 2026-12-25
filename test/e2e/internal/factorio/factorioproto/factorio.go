// Package factorioproto is a minimal Factorio multiplayer client. It joins a
// server that does not verify accounts and downloads the map, which the
// server only sends to an accepted player.
//
// Factorio publishes no protocol documentation. The message layout was learned
// from https://github.com/Hornwitser/factorio_dissector and checked against a
// real 2.1.25 server.
package factorioproto

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"net"
	"time"
)

// Message types: the low five bits of the first byte.
const (
	msgConnectionRequest       = 2
	msgConnectionRequestReply  = 3
	msgConnectionReplyConfirm  = 4
	msgConnectionAcceptOrDeny  = 5
	msgServerHeartbeat         = 7
	msgTransferBlockRequest    = 12
	msgTransferBlock           = 13
	typeMask                   = 0x1f
	flagFragmented             = 0x40
	flagLastFragment           = 0x80
	confirmFlag                = 0x8000 // in the message id: a confirmation list follows
	heartbeatHasTickClosures   = 0x02
	heartbeatHasActions        = 0x10
	actionMapReadyForDownload  = 5
	statusValid                = 0
	blockHeader                = 5 // type, block number
	propertyTreeDictionaryType = 5
)

const (
	readTimeout  = 250 * time.Millisecond
	requestBatch = 32 // map blocks asked for at once
	maxMapSize   = 64 << 20
	maxDatagram  = 65535
)

// ErrDenied reports that the server answered and refused the player.
var ErrDenied = errors.New("server refused the player")

// Release identifies one game version. A server only accepts a client with the
// same version, checksums and mods. A server prints them all when it starts.
type Release struct {
	Version           [3]byte
	Build             uint32
	CoreChecksum      uint32
	PrototypeChecksum uint32
	Mods              []Mod // in the order the server loads them
}

// Mod is one active mod of the same version as the game.
type Mod struct {
	Name     string
	Checksum uint32
}

func (r Release) String() string {
	return fmt.Sprintf("%d.%d.%d", r.Version[0], r.Version[1], r.Version[2])
}

// Map describes the world that the server sent.
type Map struct {
	PeerID uint16
	Size   int
}

type client struct {
	conn     net.Conn
	id       uint32
	incoming map[uint16]*message // partly received messages
}

type message struct {
	parts [][]byte
	total int // 0 until the last fragment arrives
}

// packet is one whole message from the server.
type packet struct {
	kind byte
	body []byte
}

// Join enters the game at addr as name and downloads the map.
func Join(ctx context.Context, addr, name string, release Release) (*Map, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var id [4]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, fmt.Errorf("make a client id: %w", err)
	}
	c := &client{conn: conn, id: binary.LittleEndian.Uint32(id[:]), incoming: map[uint16]*message{}}
	serverID, blockSize, err := c.connect(ctx, release)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	peer, err := c.login(ctx, serverID, name, release)
	if err != nil {
		return nil, fmt.Errorf("log in: %w", err)
	}
	world, err := c.waitForMap(ctx)
	if err != nil {
		return nil, fmt.Errorf("wait for the map: %w", err)
	}
	if err := c.download(ctx, world, blockSize); err != nil {
		return nil, fmt.Errorf("download the map: %w", err)
	}
	return &Map{PeerID: peer, Size: world.size}, nil
}

// connect exchanges the connection ids. The server tells its own version, so a
// changed image is reported by name instead of as a checksum mismatch.
func (c *client) connect(ctx context.Context, release Release) (serverID uint32, blockSize int, err error) {
	request := append([]byte{msgConnectionRequest, 0, 0}, release.Version[:]...)
	request = binary.LittleEndian.AppendUint32(request, release.Build)
	request = binary.LittleEndian.AppendUint32(request, c.id)
	reply, err := c.exchange(ctx, request, msgConnectionRequestReply)
	if err != nil {
		return 0, 0, err
	}
	r := &reader{b: reply}
	version := r.take(3)
	build, id := r.uint32(), r.uint32()
	serverID = r.uint32()
	blockSize = int(r.uint16()) - blockHeader
	if r.err != nil {
		return 0, 0, fmt.Errorf("read connection reply: %w", r.err)
	}
	if [3]byte(version) != release.Version || build != release.Build {
		return 0, 0, fmt.Errorf("%w: it runs %d.%d.%d build %d, this client speaks %s build %d",
			ErrDenied, version[0], version[1], version[2], build, release, release.Build)
	}
	if id != c.id || blockSize <= 0 {
		return 0, 0, errors.New("connection reply does not match the request")
	}
	return serverID, blockSize, nil
}

func (c *client) login(ctx context.Context, serverID uint32, name string, release Release) (uint16, error) {
	reply, err := c.exchange(ctx, loginMessage(c.id, serverID, name, release), msgConnectionAcceptOrDeny)
	if err != nil {
		return 0, err
	}
	return parseLoginAnswer(reply)
}

func loginMessage(clientID, serverID uint32, name string, release Release) []byte {
	b := []byte{msgConnectionReplyConfirm, 1, 0}
	b = binary.LittleEndian.AppendUint32(b, clientID)
	b = binary.LittleEndian.AppendUint32(b, serverID)
	b = binary.LittleEndian.AppendUint32(b, clientID) // game instance
	b = appendString(b, name)
	b = append(b, 0, 0, 0) // no password hash, account key or key time
	b = binary.LittleEndian.AppendUint32(b, release.CoreChecksum)
	b = binary.LittleEndian.AppendUint32(b, release.PrototypeChecksum)
	b = append(b, byte(len(release.Mods)&math.MaxUint8))
	for _, mod := range release.Mods {
		b = appendString(b, mod.Name)
		b = append(b, release.Version[:]...)
		b = binary.LittleEndian.AppendUint32(b, mod.Checksum)
	}
	// Startup mod settings: an empty dictionary.
	return append(b, propertyTreeDictionaryType, 0, 0, 0, 0, 0)
}

// parseLoginAnswer returns the peer id that the server gave the player.
func parseLoginAnswer(body []byte) (uint16, error) {
	r := &reader{b: body}
	r.uint32() // client id
	status := r.byte()
	if r.err != nil {
		return 0, fmt.Errorf("read login answer: %w", r.err)
	}
	if status != statusValid {
		return 0, fmt.Errorf("%w: status %d, its log names the reason", ErrDenied, status)
	}
	for range 3 { // game name, server hash, description
		r.skipString()
	}
	r.byte()    // latency
	r.varUint() // updates per heartbeat
	r.take(12)  // game id, Steam id
	r.skipPlayers()
	r.take(8) // sequence numbers
	peer := r.uint16()
	if r.err != nil {
		return 0, fmt.Errorf("read login answer: %w", r.err)
	}
	return peer, nil
}

// announcement is what the server says about the map before the download.
type announcement struct {
	size      int    // the zipped save
	extraSize int    // scenario data, which starts at the next whole block
	checksum  uint32 // CRC-32 of both
}

// waitForMap waits for the heartbeat that announces the saved map.
func (c *client) waitForMap(ctx context.Context) (announcement, error) {
	for {
		p, err := c.receive(ctx)
		if err != nil {
			return announcement{}, err
		}
		if p == nil || p.kind != msgServerHeartbeat {
			continue
		}
		world, found := findAnnouncement(p.body)
		if !found {
			continue
		}
		if world.size == 0 || world.size > maxMapSize || world.extraSize > maxMapSize {
			return announcement{}, fmt.Errorf("server announces a map of %d and %d bytes", world.size, world.extraSize)
		}
		return world, nil
	}
}

// findAnnouncement looks for the map announcement in a heartbeat. The server
// sends it as the first action of a heartbeat without game ticks.
func findAnnouncement(heartbeat []byte) (announcement, bool) {
	r := &reader{b: heartbeat}
	flags := r.byte()
	r.uint32() // sequence number
	if flags&heartbeatHasActions == 0 || flags&heartbeatHasTickClosures != 0 {
		return announcement{}, false
	}
	r.varUint() // number of actions
	if r.byte() != actionMapReadyForDownload {
		return announcement{}, false
	}
	world := announcement{size: r.mapSize(), extraSize: r.mapSize(), checksum: r.uint32()}
	return world, r.err == nil
}

// download asks for every block of the map and checks the checksum.
func (c *client) download(ctx context.Context, world announcement, blockSize int) error {
	size, extraSize := world.size, world.extraSize
	extraStart := (size + blockSize - 1) / blockSize * blockSize
	blocks := (extraStart + extraSize + blockSize - 1) / blockSize
	data := make([]byte, blocks*blockSize)
	received := make([]bool, blocks)
	for missing := blocks; missing > 0; {
		n, err := c.requestMissing(received)
		if err != nil {
			return err
		}
		// Heartbeats keep coming, so only a new block extends the wait.
		for retryAt := time.Now().Add(readTimeout); n > 0 && time.Now().Before(retryAt); {
			p, err := c.receive(ctx)
			if err != nil {
				return err
			}
			if p == nil {
				break // a block was lost: ask again
			}
			if p.kind != msgTransferBlock || len(p.body) < 4 {
				continue
			}
			i := int(binary.LittleEndian.Uint32(p.body))
			if i >= blocks || received[i] {
				continue
			}
			start := i * blockSize
			copy(data[start:start+blockSize], p.body[4:])
			received[i] = true
			missing--
			n--
			retryAt = time.Now().Add(readTimeout)
		}
	}
	sum := crc32.ChecksumIEEE(data[:size])
	sum = crc32.Update(sum, crc32.IEEETable, data[extraStart:extraStart+extraSize])
	if sum != world.checksum {
		return fmt.Errorf("map checksum is %d, server announced %d", sum, world.checksum)
	}
	return nil
}

// requestMissing asks for the first blocks that have not arrived and returns
// how many it asked for.
func (c *client) requestMissing(received []bool) (int, error) {
	n := 0
	for i, ok := range received {
		if ok {
			continue
		}
		if err := c.send(binary.LittleEndian.AppendUint32([]byte{msgTransferBlockRequest}, uint32(i))); err != nil {
			return 0, err
		}
		if n++; n == requestBatch {
			break
		}
	}
	return n, nil
}

// exchange sends request until a message of the wanted kind arrives.
func (c *client) exchange(ctx context.Context, request []byte, want byte) ([]byte, error) {
	for {
		if err := c.send(request); err != nil {
			return nil, err
		}
		for resendAt := time.Now().Add(readTimeout); time.Now().Before(resendAt); {
			p, err := c.receive(ctx)
			if err != nil {
				return nil, err
			}
			if p != nil && p.kind == want {
				return p.body, nil
			}
		}
	}
}

func (c *client) send(b []byte) error {
	if _, err := c.conn.Write(b); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	return nil
}

// receive reads one datagram. It returns nil when none arrived in time or when
// the message still misses fragments.
func (c *client) receive(ctx context.Context) (*packet, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("receive: %w", err)
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
		return nil, fmt.Errorf("set deadline: %w", err)
	}
	buf := make([]byte, maxDatagram)
	n, err := c.conn.Read(buf)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("receive: %w", err)
	}
	return c.parse(buf[:n])
}

// parse removes the header and puts fragments together.
func (c *client) parse(datagram []byte) (*packet, error) {
	r := &reader{b: datagram}
	flags := r.byte()
	if flags&flagFragmented == 0 {
		if r.err != nil {
			return nil, fmt.Errorf("read header: %w", r.err)
		}
		return &packet{kind: flags & typeMask, body: r.b}, nil
	}
	id, part := r.uint16(), int(r.byte())
	if id&confirmFlag != 0 {
		r.take(4 * int(r.byte())) // ids of our messages that the server has
	}
	if r.err != nil {
		return nil, fmt.Errorf("read header: %w", r.err)
	}
	id &^= confirmFlag
	m := c.incoming[id]
	if m == nil {
		m = &message{}
		c.incoming[id] = m
	}
	for len(m.parts) <= part {
		m.parts = append(m.parts, nil)
	}
	m.parts[part] = r.b
	if flags&flagLastFragment != 0 {
		m.total = part + 1
	}
	if m.total == 0 || len(m.parts) < m.total {
		return nil, nil
	}
	var body []byte
	for _, p := range m.parts {
		if p == nil {
			return nil, nil
		}
		body = append(body, p...)
	}
	delete(c.incoming, id)
	return &packet{kind: flags & typeMask, body: body}, nil
}
