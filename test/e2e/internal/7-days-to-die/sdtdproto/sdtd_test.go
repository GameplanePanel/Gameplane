package sdtdproto

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"testing"
)

func TestDisplayVersion(t *testing.T) {
	for _, tc := range []struct {
		release      byte
		major, minor int32
		want         string
	}{{1, 3, 50, "V 3.5.0"}, {1, 2, 4, "V 2.4"}, {0, 21, 2, "Alpha 21.2"}} {
		if got := displayVersion(tc.release, tc.major, tc.minor); got != tc.want {
			t.Errorf("displayVersion(%d, %d, %d) = %q, want %q", tc.release, tc.major, tc.minor, got, tc.want)
		}
	}
}

func TestParseEnvelope(t *testing.T) {
	plain := envelope(7, []byte("body"))
	var deflated bytes.Buffer
	w, err := flate.NewWriter(&deflated, flate.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain[envelopeHeader:]); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	compressed := binary.LittleEndian.AppendUint32([]byte{0}, uint32(deflated.Len()))
	compressed = append(compressed, 1, 0, 1, 0)
	compressed = append(compressed, deflated.Bytes()...)

	for name, message := range map[string][]byte{"plain": plain, "compressed": compressed} {
		packages, err := parseEnvelope(message)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(packages) != 1 || packages[0].id != 7 || string(packages[0].body) != "body" {
			t.Errorf("%s: got %+v", name, packages)
		}
	}
	encrypted := bytes.Clone(plain)
	encrypted[6] = 1
	for name, message := range map[string][]byte{
		"empty": nil, "cut short": plain[:len(plain)-1], "encrypted": encrypted,
	} {
		if _, err := parseEnvelope(message); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// packageIDs builds the server's first package.
func packageIDs(eac byte, names ...string) []byte {
	b := []byte{1}
	for _, v := range []uint32{3, 50, 0, uint32(len(names))} {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	for _, name := range names {
		b = appendString(b, name)
	}
	return append(b, eac)
}

func TestReadPackageIDs(t *testing.T) {
	s := &session{}
	if err := s.readPackageIDs(packageIDs(0, "NetPackagePackageIds", "NetPackagePlayerId")); err != nil {
		t.Fatal(err)
	}
	if s.version != "V 3.5.0" || s.ids["NetPackagePlayerId"] != 1 {
		t.Errorf("read version %q and ids %v", s.version, s.ids)
	}
	if err := new(session).readPackageIDs(packageIDs(1)); !errors.Is(err, ErrDenied) {
		t.Errorf("a server with EasyAntiCheat gives %v, want a refusal", err)
	}
	if err := new(session).readPackageIDs([]byte{1, 3}); err == nil {
		t.Error("a list that is cut short gives no error")
	}
}

func TestHandlePackage(t *testing.T) {
	names := []string{"NetPackagePackageIds", "NetPackagePlayerId", "NetPackagePlayerLoginAnswer", "NetPackagePlayerDenied"}
	handle := func(id uint16, body []byte) (*Player, error) {
		s := &session{names: names, ids: map[string]uint16{}, version: "V 3.5.0"}
		return s.handlePackage(gamePackage{id: id, body: body})
	}
	player, err := handle(1, []byte{171, 0, 0, 0})
	if err != nil || player == nil || player.EntityID != 171 || player.Version != "V 3.5.0" {
		t.Errorf("player id package gives %+v, %v", player, err)
	}
	if _, err := handle(1, make([]byte, 4)); err == nil {
		t.Error("entity 0 gives no error")
	}
	if _, err := handle(2, appendString([]byte{0}, "server is full")); !errors.Is(err, ErrDenied) {
		t.Errorf("a refused login gives %v", err)
	}
	if _, err := handle(3, appendString(make([]byte, 16), "banned")); !errors.Is(err, ErrDenied) {
		t.Errorf("a denied player gives %v", err)
	}
	if _, err := handle(9, nil); err == nil {
		t.Error("an unknown package id gives no error")
	}
}
