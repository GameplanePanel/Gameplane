package heartbeat

import "testing"

// The status counts are int32. One larger number would make the API server
// refuse the whole patch, so it is reported as unknown.
func TestSendOnce_PlayerCountsOutOfRangeAreUnknown(t *testing.T) {
	for _, tc := range []struct {
		name, out  string
		online, mx any
	}{
		{"online too large", "There are 99999999999 of a max of 20 players online:", nil, nil},
		{"online wraps int64", "There are 18446744073709551619 players online", nil, nil},
		{"max too large", "There are 3 of a max of 99999999999 players online:", float64(3), nil},
		{"largest value", "There are 2147483647 of a max of 2147483647 players online:", float64(2147483647), float64(2147483647)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := runSendOnce(t, tc.out)
			if agent["playersOnline"] != tc.online {
				t.Errorf("playersOnline = %v, want %v", agent["playersOnline"], tc.online)
			}
			if agent["playersMax"] != tc.mx {
				t.Errorf("playersMax = %v, want %v", agent["playersMax"], tc.mx)
			}
			if _, ok := agent["lastHeartbeat"].(string); !ok {
				t.Error("lastHeartbeat missing")
			}
		})
	}
}
