package terrariaproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// tModLoader puts its mod handshake between ConnectRequest and
// ContinueConnecting. Its server answers an accepted ConnectRequest with the
// list of mods the client needs (SyncMods); the client loads them and sends an
// empty SyncMods back; the server then sends its mod IDs and the normal
// ContinueConnecting. The server takes the client's word that the mods are
// loaded, so a client without any mod code can complete the handshake.
const (
	msgSyncMods = 251

	modHashLen = 20
)

// versionProbe is a ConnectRequest version no server runs. The kick it gets
// names the version the server does run.
const versionProbe = "tModLoader v0.0.0.0"

// serverVersionRE finds the server's version in a tModLoader version kick:
// "... (You are on <client>, server is on tModLoader v2026.10.3.1)". Preview
// and development builds have a suffix after the number.
var serverVersionRE = regexp.MustCompile(`server is on (tModLoader v(\d+\.\d+\.\d+)\.\d+[^)]*)\)`)

// Mod is one mod a tModLoader server requires from its clients.
type Mod struct {
	Name    string
	Version string
}

// ConnectTModLoader dials addr and completes the tModLoader handshake. It
// first asks the server for its version, because a tModLoader server only
// accepts clients of the same release. The returned mods are the ones the
// server requires, which is none on a server without mods.
func ConnectTModLoader(ctx context.Context, addr string) (*Conn, *ConnectResult, []Mod, error) {
	version, err := tModLoaderVersion(ctx, addr)
	if err != nil {
		return nil, nil, nil, err
	}

	c, err := dialAndRequest(ctx, addr, version)
	if err != nil {
		return nil, nil, nil, err
	}
	conn := &Conn{c: c}
	slot, mods, err := conn.syncMods()
	if err != nil {
		_ = conn.Close()
		return nil, nil, nil, err
	}
	return conn, &ConnectResult{Slot: slot, Version: version}, mods, nil
}

// tModLoaderVersion returns the ConnectRequest version string addr accepts:
// the server's version name, "!", and the version its network code is
// compatible with, which is the release without its patch number.
func tModLoaderVersion(ctx context.Context, addr string) (string, error) {
	c, err := dialAndRequest(ctx, addr, versionProbe)
	if err != nil {
		return "", err
	}
	defer func() { _ = c.Close() }()

	typ, body, err := readMessage(c)
	if err != nil {
		return "", fmt.Errorf("terraria: read version kick: %w", err)
	}
	if typ != msgDisconnect {
		return "", fmt.Errorf("terraria: version probe got message type %d, want a version kick", typ)
	}
	reason, _ := parseNetworkText(body)
	m := serverVersionRE.FindStringSubmatch(reason)
	if m == nil {
		return "", fmt.Errorf("terraria: kick names no tModLoader version: %q", reason)
	}
	return strings.TrimSpace(m[1]) + "!" + m[2], nil
}

// syncMods runs the handshake from the server's answer to ConnectRequest up to
// ContinueConnecting, and returns the player slot and the required mods.
func (c *Conn) syncMods() (byte, []Mod, error) {
	var mods []Mod
	synced := false
	for {
		typ, body, err := readMessage(c.c)
		if err != nil {
			return 0, nil, fmt.Errorf("terraria: read tModLoader handshake: %w", err)
		}
		switch typ {
		case msgSyncMods:
			if mods, err = parseSyncMods(body); err != nil {
				return 0, nil, err
			}
			if err := writeMessage(c.c, msgSyncMods, nil); err != nil {
				return 0, nil, fmt.Errorf("terraria: send SyncMods: %w", err)
			}
			synced = true
		case msgContinueConnecting:
			if !synced {
				return 0, nil, errors.New("terraria: server skipped the mod handshake; it is not a tModLoader server")
			}
			if len(body) == 0 {
				return 0, nil, errors.New("terraria: ContinueConnecting without a player slot")
			}
			return body[0], mods, nil
		case msgPasswordRequired:
			return 0, nil, ErrPasswordRequired
		case msgDisconnect:
			reason, subs := parseNetworkText(body)
			return 0, nil, fmt.Errorf("terraria: server disconnected: %s %v", reason, subs)
		default:
			// The server's mod IDs arrive here; this client has no use for them.
		}
	}
}

// parseSyncMods decodes the server's mod list: a count, then for each mod its
// name, version, file hash, and server-side configs (name and JSON).
func parseSyncMods(body []byte) ([]Mod, error) {
	r := bytes.NewReader(body)
	count, err := readCount(r)
	if err != nil {
		return nil, fmt.Errorf("terraria: SyncMods mod count: %w", err)
	}
	var mods []Mod
	for i := range count {
		var m Mod
		if m.Name, err = readString(r); err != nil {
			return nil, fmt.Errorf("terraria: SyncMods mod %d name: %w", i, err)
		}
		if m.Version, err = readString(r); err != nil {
			return nil, fmt.Errorf("terraria: SyncMods mod %s version: %w", m.Name, err)
		}
		var hash [modHashLen]byte
		if _, err = io.ReadFull(r, hash[:]); err != nil {
			return nil, fmt.Errorf("terraria: SyncMods mod %s hash: %w", m.Name, err)
		}
		configs, err := readCount(r)
		if err != nil {
			return nil, fmt.Errorf("terraria: SyncMods mod %s config count: %w", m.Name, err)
		}
		for range 2 * configs {
			if _, err := readString(r); err != nil {
				return nil, fmt.Errorf("terraria: SyncMods mod %s config: %w", m.Name, err)
			}
		}
		mods = append(mods, m)
	}
	return mods, nil
}

// readCount reads an int32 count. Every counted item takes at least one byte,
// so a count larger than the rest of the message is malformed.
func readCount(r *bytes.Reader) (int, error) {
	var n int32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return 0, err
	}
	if n < 0 || int(n) > r.Len() {
		return 0, fmt.Errorf("count %d does not fit the remaining %d bytes", n, r.Len())
	}
	return int(n), nil
}
