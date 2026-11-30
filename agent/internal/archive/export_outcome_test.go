package archive

import (
	"errors"
	"fmt"
	"testing"
)

func TestWithDumpOutcome(t *testing.T) {
	transcodeErr := errors.New("read archive: archive/tar: invalid tar header")
	dumpErr := errors.New("restic dump: exit status 1: Fatal: repository is locked")
	wrapped := fmt.Errorf("read archive: %w", dumpErr)

	tests := []struct {
		name       string
		err        error
		dumpErr    error
		stderrTail string
		want       string
		wantIs     []error
	}{
		{
			name: "no error at all",
		},
		{
			name:    "only the dump failed",
			dumpErr: dumpErr,
			want:    dumpErr.Error(),
			wantIs:  []error{dumpErr},
		},
		{
			name:    "dump error is added to a different error",
			err:     transcodeErr,
			dumpErr: dumpErr,
			want:    transcodeErr.Error() + " (" + dumpErr.Error() + ")",
			wantIs:  []error{transcodeErr, dumpErr},
		},
		{
			name:    "error that already wraps the dump error is unchanged",
			err:     wrapped,
			dumpErr: dumpErr,
			want:    wrapped.Error(),
			wantIs:  []error{dumpErr},
		},
		{
			name:       "stderr of a clean dump is added",
			err:        transcodeErr,
			stderrTail: "warning: pack file is damaged",
			want:       transcodeErr.Error() + " (restic stderr: warning: pack file is damaged)",
			wantIs:     []error{transcodeErr},
		},
		{
			name:   "error without dump output is unchanged",
			err:    transcodeErr,
			want:   transcodeErr.Error(),
			wantIs: []error{transcodeErr},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := withDumpOutcome(tc.err, tc.dumpErr, tc.stderrTail)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("got %v, want nil", got)
				}
				return
			}
			if got == nil || got.Error() != tc.want {
				t.Fatalf("got %v, want %q", got, tc.want)
			}
			for _, target := range tc.wantIs {
				if !errors.Is(got, target) {
					t.Fatalf("%v does not wrap %v", got, target)
				}
			}
		})
	}
}
