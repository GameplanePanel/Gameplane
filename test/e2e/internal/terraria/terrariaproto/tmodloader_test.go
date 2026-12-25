package terrariaproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

const versionKick = "You are not using the same version as this server.\n(You are on tModLoader v0.0.0.0, server is on tModLoader v2026.10.3.1)"

// literalText encodes a NetworkText literal, the body of a Disconnect.
func literalText(s string) []byte {
	var buf bytes.Buffer
	buf.WriteByte(0)
	writeString(&buf, s)
	return buf.Bytes()
}

type fakeConfig struct{ name, json string }

// syncModsBody encodes a SyncMods message with the given mods, each carrying
// the same configs.
func syncModsBody(mods []Mod, configs ...fakeConfig) []byte {
	var buf bytes.Buffer
	buf.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(mods))))
	for _, m := range mods {
		writeString(&buf, m.Name)
		writeString(&buf, m.Version)
		buf.Write(make([]byte, modHashLen))
		buf.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(configs))))
		for _, c := range configs {
			writeString(&buf, c.name)
			writeString(&buf, c.json)
		}
	}
	return buf.Bytes()
}

// serveTModLoader answers every connection the way a tModLoader server does:
// a version kick for any version but want, session for the right one.
func serveTModLoader(t *testing.T, kick, want string, session func(net.Conn)) string {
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
			_, body, err := readMessage(c)
			if err == nil {
				if version, _ := readString(bytes.NewReader(body)); version == want {
					session(c)
				} else {
					_ = writeMessage(c, msgDisconnect, literalText(kick))
				}
			}
			_ = c.Close()
		}
	}()
	return l.Addr().String()
}

func TestConnectTModLoader(t *testing.T) {
	t.Parallel()
	required := []Mod{{Name: "CalamityMod", Version: "2.0.4"}, {Name: "MagicStorage", Version: "0.6"}}
	const want = "tModLoader v2026.10.3.1!2026.10.3"

	addr := serveTModLoader(t, versionKick, want, func(c net.Conn) {
		_ = writeMessage(c, msgSyncMods, syncModsBody(required, fakeConfig{"ServerConfig", `{"A":1}`}))
		// Only an empty SyncMods from the client continues the handshake.
		if typ, body, err := readMessage(c); err != nil || typ != msgSyncMods || len(body) != 0 {
			return
		}
		_ = writeMessage(c, 250, []byte{0, 0, 0, 0}) // the server's mod IDs
		_ = writeMessage(c, msgContinueConnecting, []byte{3, 0})
		if typ, _, err := readMessage(c); err != nil || typ != msgRequestWorldData {
			return
		}
		_ = writeMessage(c, msgWorldData, []byte{1})
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, res, mods, err := ConnectTModLoader(ctx, addr)
	if err != nil {
		t.Fatalf("ConnectTModLoader: %v", err)
	}
	defer conn.Close()
	if res.Slot != 3 || res.Version != want {
		t.Errorf("result = %+v, want slot 3 and version %q", res, want)
	}
	if !slices.Equal(mods, required) {
		t.Errorf("mods = %v, want %v", mods, required)
	}
	if err := conn.RequestWorldData(ctx); err != nil {
		t.Errorf("RequestWorldData: %v", err)
	}
}

func TestConnectTModLoaderErrors(t *testing.T) {
	t.Parallel()
	const want = "tModLoader v2026.10.3.1!2026.10.3"

	tests := []struct {
		name    string
		kick    string
		session func(net.Conn)
		wantErr string
	}{
		{
			name:    "kick names no version",
			kick:    "You are banned from this server.",
			wantErr: "names no tModLoader version",
		},
		{
			name:    "accepted version is still kicked",
			kick:    versionKick,
			session: func(c net.Conn) { _ = writeMessage(c, msgDisconnect, literalText("Server is full")) },
			wantErr: "Server is full",
		},
		{
			name:    "mod handshake skipped",
			kick:    versionKick,
			session: func(c net.Conn) { _ = writeMessage(c, msgContinueConnecting, []byte{0, 0}) },
			wantErr: "skipped the mod handshake",
		},
		{
			name: "no player slot",
			kick: versionKick,
			session: func(c net.Conn) {
				_ = writeMessage(c, msgSyncMods, syncModsBody(nil))
				_, _, _ = readMessage(c)
				_ = writeMessage(c, msgContinueConnecting, nil)
			},
			wantErr: "without a player slot",
		},
		{
			name:    "malformed mod list",
			kick:    versionKick,
			session: func(c net.Conn) { _ = writeMessage(c, msgSyncMods, []byte{1, 0}) },
			wantErr: "SyncMods mod count",
		},
		{
			name:    "connection dropped",
			kick:    versionKick,
			session: func(net.Conn) {},
			wantErr: "read tModLoader handshake",
		},
		{
			name:    "password",
			kick:    versionKick,
			session: func(c net.Conn) { _ = writeMessage(c, msgPasswordRequired, nil) },
			wantErr: ErrPasswordRequired.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			addr := serveTModLoader(t, tt.kick, want, tt.session)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			conn, _, _, err := ConnectTModLoader(ctx, addr)
			if err == nil {
				_ = conn.Close()
				t.Fatal("ConnectTModLoader succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
			if tt.name == "password" && !errors.Is(err, ErrPasswordRequired) {
				t.Errorf("error = %v, want ErrPasswordRequired", err)
			}
		})
	}
}

// TestTModLoaderVersionBuilds checks the version string for release and
// preview builds, whose names carry a suffix.
func TestTModLoaderVersionBuilds(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"tModLoader v2026.10.3.1":         "tModLoader v2026.10.3.1!2026.10.3",
		"tModLoader v2026.11.1.0 Preview": "tModLoader v2026.11.1.0 Preview!2026.11.1",
	}
	for server, want := range tests {
		t.Run(server, func(t *testing.T) {
			t.Parallel()
			addr := serveTModLoader(t, "Wrong version.\n(You are on tModLoader v0.0.0.0, server is on "+server+")", want, func(net.Conn) {})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			got, err := tModLoaderVersion(ctx, addr)
			if err != nil {
				t.Fatalf("tModLoaderVersion: %v", err)
			}
			if got != want {
				t.Errorf("version = %q, want %q", got, want)
			}
		})
	}
}

// TestParseSyncModsMalformed checks that a cut or lying mod list is an error at
// every field, not a panic or a large allocation.
func TestParseSyncModsMalformed(t *testing.T) {
	t.Parallel()
	full := syncModsBody([]Mod{{Name: "Mod", Version: "1.0"}}, fakeConfig{"Config", "{}"})
	for n := range full {
		if _, err := parseSyncMods(full[:n]); err == nil {
			t.Errorf("parseSyncMods accepted the first %d of %d bytes", n, len(full))
		}
	}
	for _, count := range []uint32{1 << 31, 1<<31 - 1} {
		if _, err := parseSyncMods(binary.LittleEndian.AppendUint32(nil, count)); err == nil {
			t.Errorf("parseSyncMods accepted mod count %#x", count)
		}
	}
}
