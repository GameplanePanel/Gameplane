package auth

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"
)

func TestAgainIfMissing(t *testing.T) {
	broken := errors.New("broken")
	for name, tc := range map[string]struct {
		missing int
		then    error
		reads   int
		want    error
	}{
		"there":                 {reads: 1},
		"changed while read":    {missing: 1, reads: 2},
		"broken is final":       {then: broken, reads: 1, want: broken},
		"missing for good":      {missing: readAttempts, reads: readAttempts, want: fs.ErrNotExist},
		"broken after a change": {missing: 1, then: broken, reads: 2, want: broken},
	} {
		t.Run(name, func(t *testing.T) {
			reads := 0
			got, err := againIfMissing(func() (int, error) {
				reads++
				if reads <= tc.missing {
					return 0, fmt.Errorf("read: %w", fs.ErrNotExist)
				}
				return reads, tc.then
			})
			if reads != tc.reads || !errors.Is(err, tc.want) {
				t.Fatalf("%d reads and %v, want %d and %v", reads, err, tc.reads, tc.want)
			}
			if tc.want == nil && got != tc.reads {
				t.Fatalf("got %d", got)
			}
		})
	}
}
