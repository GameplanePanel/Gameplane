// Package sdtdproto is a headless 7 Days to Die client that goes as far as
// having a player entity in the world.
//
// The game sends its own packages over LiteNetLib. Their layout comes from two
// public projects, checked against a real V 3.5.0 server:
//   - https://github.com/hordeforge/7dtd-loadgen (MIT)
//   - https://github.com/hordeforge/7dtd-engine-research (CC BY 4.0)
//
// The server must run without EasyAntiCheat and accept the "Local" platform,
// which signs a player in by name, without a Steam or Epic account.
package sdtdproto

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/litenet"
)

const (
	challengeMarker = 0xca
	challengeSize   = 17 // marker and a GUID

	envelopeHeader = 9 // channel, payload size, compressed, encrypted, package count
	maxInflated    = 64 << 20
	maxPackageIDs  = 4096

	// packageIDsID is fixed: the server sends the names of all other packages in it.
	packageIDsID = 0
)

// Player is the entity that the server created for the client.
type Player struct {
	EntityID int32
	Version  string // server version, as the game displays it
}

// ErrDenied reports that the server read the login and refused the player.
var ErrDenied = errors.New("server denied the player")

type session struct {
	conn    *litenet.Conn
	name    string
	ids     map[string]uint16
	names   []string
	version string
	spawned bool // the spawn request is sent
}

// Join signs in as name and returns once the server has created the player.
func Join(ctx context.Context, addr, name string) (*Player, error) {
	// The connection request carries the server password; an open server
	// compares it with an empty string.
	conn, err := litenet.Dial(ctx, addr, make([]byte, 2))
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close() }()

	s := &session{conn: conn, name: name}
	for {
		message, err := conn.Receive(ctx)
		if err != nil {
			return nil, fmt.Errorf("join: %w", err)
		}
		player, err := s.handleMessage(message)
		if err != nil {
			return nil, err
		}
		if player != nil {
			return player, nil
		}
	}
}

func (s *session) handleMessage(message []byte) (*Player, error) {
	if len(message) == challengeSize && message[0] == challengeMarker {
		return nil, s.conn.Send(message) // the server wants its own bytes back
	}
	packages, err := parseEnvelope(message)
	if err != nil {
		return nil, err
	}
	for _, p := range packages {
		player, err := s.handlePackage(p)
		if player != nil || err != nil {
			return player, err
		}
	}
	return nil, nil
}

func (s *session) handlePackage(p gamePackage) (*Player, error) {
	if s.ids == nil {
		if p.id != packageIDsID {
			return nil, nil
		}
		if err := s.readPackageIDs(p.body); err != nil {
			return nil, err
		}
		return nil, s.send("NetPackagePlayerLogin", loginBody(s.name, s.version))
	}
	if int(p.id) >= len(s.names) {
		return nil, fmt.Errorf("package id %d is not in the server's list", p.id)
	}
	r := &reader{b: p.body}
	switch s.names[p.id] {
	case "NetPackageAuthConfirmation":
		return nil, s.send("NetPackageAuthConfirmation", nil)
	case "NetPackagePlayerDenied":
		reason := r.int32()
		r.skip(12) // detail code and ban end
		return nil, fmt.Errorf("%w: reason %d %q", ErrDenied, reason, r.string())
	case "NetPackagePlayerLoginAnswer":
		allowed, answer := r.byte(), r.string()
		if r.err != nil {
			return nil, fmt.Errorf("read login answer: %w", r.err)
		}
		if allowed == 0 {
			return nil, fmt.Errorf("%w: %s", ErrDenied, answer)
		}
		return nil, s.send("NetPackageRequestToEnterGame", nil)
	case "NetPackageGameStats":
		// The last package of the world description. The server repeats it later.
		if s.spawned {
			return nil, nil
		}
		s.spawned = true
		return nil, s.send("NetPackageRequestToSpawnPlayer", spawnBody())
	case "NetPackagePlayerId":
		entity := r.int32()
		if r.err != nil {
			return nil, fmt.Errorf("read player id: %w", r.err)
		}
		if entity <= 0 {
			return nil, fmt.Errorf("server returned player entity %d", entity)
		}
		return &Player{EntityID: entity, Version: s.version}, nil
	}
	return nil, nil
}

// readPackageIDs reads the server version and the package names, whose
// position is their id. Ids change between game versions.
func (s *session) readPackageIDs(body []byte) error {
	r := &reader{b: body}
	release, major, minor, _ := r.byte(), r.int32(), r.int32(), r.int32()
	count := r.int32()
	if r.err == nil && (count < 0 || count > maxPackageIDs) {
		return fmt.Errorf("server lists %d packages", count)
	}
	for range count {
		s.names = append(s.names, r.string())
	}
	eac := r.byte()
	if r.err != nil {
		return fmt.Errorf("read package list: %w", r.err)
	}
	if eac != 0 {
		return fmt.Errorf("%w: it requires EasyAntiCheat", ErrDenied)
	}
	s.version = displayVersion(release, major, minor)
	s.ids = make(map[string]uint16, len(s.names))
	for i, name := range s.names {
		s.ids[name] = uint16(i)
	}
	return nil
}

func (s *session) send(name string, body []byte) error {
	id, ok := s.ids[name]
	if !ok {
		return fmt.Errorf("server does not know package %s", name)
	}
	if err := s.conn.Send(envelope(id, body)); err != nil {
		return fmt.Errorf("send %s: %w", name, err)
	}
	return nil
}

// displayVersion renders a version the way the login check compares it. Since
// game version 3 the minor number holds two digits: 50 is shown as 5.0.
func displayVersion(release byte, major, minor int32) string {
	prefix := "V"
	if release == 0 {
		prefix = "Alpha"
	}
	if release == 1 && major >= 3 {
		return fmt.Sprintf("%s %d.%d.%d", prefix, major, minor/10, minor%10)
	}
	return fmt.Sprintf("%s %d.%d", prefix, major, minor)
}

func loginBody(name, version string) []byte {
	b := appendString(nil, name)
	for range 2 { // platform user, then cross-platform user
		b = append(b, 1, 1)
		b = appendString(b, "Local")
		b = appendString(b, name)
		b = appendString(b, "") // ticket
	}
	b = appendString(b, version)
	b = appendString(b, version) // compatibility version
	return binary.LittleEndian.AppendUint64(b, 0)
}

func spawnBody() []byte {
	b := binary.LittleEndian.AppendUint16(nil, 4) // view distance in chunks
	b = binary.LittleEndian.AppendUint32(b, 5)    // profile format
	b = appendString(b, "BaseMale")               // archetype
	b = append(b, 1)                              // male
	b = appendString(b, "White")                  // race
	b = append(b, 0)                              // face variant
	for range 5 {                                 // hair, its color, mustache, chops, beard
		b = appendString(b, "")
	}
	b = appendString(b, "Blue01")                          // eye color
	return binary.LittleEndian.AppendUint32(b, ^uint32(0)) // spawn near nobody
}

type gamePackage struct {
	id   uint16
	body []byte
}

func envelope(id uint16, body []byte) []byte {
	content := 2 + len(body)
	b := []byte{0}
	b = binary.LittleEndian.AppendUint32(b, uint32((4+content)&math.MaxUint32))
	b = append(b, 0, 0) // not compressed, not encrypted
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint32(b, uint32(content&math.MaxUint32))
	b = binary.LittleEndian.AppendUint16(b, id)
	return append(b, body...)
}

func parseEnvelope(message []byte) ([]gamePackage, error) {
	if len(message) < envelopeHeader {
		return nil, fmt.Errorf("message of %d bytes is too short", len(message))
	}
	payload := message[envelopeHeader:]
	if size := binary.LittleEndian.Uint32(message[1:]); uint64(size) != uint64(len(payload)) {
		return nil, fmt.Errorf("message announces %d bytes but holds %d", size, len(payload))
	}
	if message[6] != 0 {
		return nil, errors.New("server encrypts its messages")
	}
	if message[5] != 0 {
		inflated, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(payload)), maxInflated))
		if err != nil {
			return nil, fmt.Errorf("decompress message: %w", err)
		}
		payload = inflated
	}
	var packages []gamePackage
	for range binary.LittleEndian.Uint16(message[7:]) {
		if len(payload) < 6 {
			return nil, errors.New("package header is cut short")
		}
		size := binary.LittleEndian.Uint32(payload)
		payload = payload[4:]
		if size < 2 || uint64(size) > uint64(len(payload)) {
			return nil, fmt.Errorf("package of %d bytes does not fit its message", size)
		}
		packages = append(packages, gamePackage{id: binary.LittleEndian.Uint16(payload), body: payload[2:size]})
		payload = payload[size:]
	}
	return packages, nil
}
