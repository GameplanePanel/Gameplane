package mods

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateComponent_RejectEmpty(t *testing.T) {
	err := validateComponent("")
	if !errors.Is(err, ErrEmpty) {
		t.Fatalf("got %v, want ErrEmpty", err)
	}
}

func TestValidateComponent_RejectDot(t *testing.T) {
	err := validateComponent(".")
	if !errors.Is(err, ErrDot) {
		t.Fatalf("got %v, want ErrDot", err)
	}
}

func TestValidateComponent_RejectDotDot(t *testing.T) {
	err := validateComponent("..")
	if !errors.Is(err, ErrDotDot) {
		t.Fatalf("got %v, want ErrDotDot", err)
	}
}

func TestValidateComponent_RejectTraversalPrefix(t *testing.T) {
	err := validateComponent("../../../etc/passwd")
	if !errors.Is(err, ErrTraversal) {
		t.Fatalf("got %v, want ErrTraversal", err)
	}
}

func TestValidateComponent_RejectAbsolutePath(t *testing.T) {
	err := validateComponent("/etc/passwd")
	if !errors.Is(err, ErrAbsolute) {
		t.Fatalf("got %v, want ErrAbsolute", err)
	}
}

func TestValidateComponent_RejectEmbeddedSeparator(t *testing.T) {
	err := validateComponent("subdir/file.txt")
	if !errors.Is(err, ErrSeparator) {
		t.Fatalf("got %v, want ErrSeparator", err)
	}
}

func TestValidateComponent_RejectBackslash(t *testing.T) {
	err := validateComponent("file\\dir.txt")
	if !errors.Is(err, ErrControlChar) {
		t.Fatalf("got %v, want ErrControlChar (backslash)", err)
	}
}

func TestValidateComponent_RejectLeadingDot(t *testing.T) {
	err := validateComponent(".hidden")
	if !errors.Is(err, ErrLeadingDot) {
		t.Fatalf("got %v, want ErrLeadingDot", err)
	}
}

func TestValidateComponent_RejectTooLong(t *testing.T) {
	longName := strings.Repeat("a", 201)
	err := validateComponent(longName)
	if !errors.Is(err, ErrTooLong) {
		t.Fatalf("got %v, want ErrTooLong", err)
	}
}

func TestValidateComponent_RejectControlCharacters(t *testing.T) {
	tests := []struct {
		name      string
		component string
		want      error
	}{
		{"null", "file\x00.txt", ErrControlChar},
		{"tab", "file\t.txt", ErrControlChar},
		{"newline", "file\n.txt", ErrControlChar},
		{"del", "file\x7f.txt", ErrControlChar},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateComponent(tt.component)
			if !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestValidateComponent_AcceptOrdinaryName(t *testing.T) {
	if err := validateComponent("mymod"); err != nil {
		t.Fatalf("validateComponent failed: %v", err)
	}
}

func TestValidateComponent_AcceptNameWithMaxLength(t *testing.T) {
	name := strings.Repeat("a", 200)
	if err := validateComponent(name); err != nil {
		t.Fatalf("validateComponent failed: %v", err)
	}
}
