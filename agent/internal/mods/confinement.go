package mods

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// validateComponent checks that the component satisfies all confinement rules.
// It rejects path separators, traversal, absolute paths, leading dots, etc.
func validateComponent(component string) error {
	component = strings.TrimSpace(component)

	if component == "" {
		return fmt.Errorf("component is empty: %w", ErrEmpty)
	}

	if component == "." {
		return fmt.Errorf("component is '.': %w", ErrDot)
	}

	if component == ".." {
		return fmt.Errorf("component is '..': %w", ErrDotDot)
	}

	if strings.HasPrefix(component, "../") {
		return fmt.Errorf("component has '../' prefix: %w", ErrTraversal)
	}

	if strings.HasPrefix(component, "/") {
		return fmt.Errorf("component is absolute: %w", ErrAbsolute)
	}

	if strings.Contains(component, string(os.PathSeparator)) {
		return fmt.Errorf("component contains path separator: %w", ErrSeparator)
	}

	if strings.HasPrefix(component, ".") {
		return fmt.Errorf("component has leading dot: %w", ErrLeadingDot)
	}

	if len(component) > 200 {
		return fmt.Errorf("component is too long: %w", ErrTooLong)
	}

	// Reject control characters (U+0000-U+001F, U+007F) and backslash.
	for _, r := range component {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return fmt.Errorf("component contains illegal character: %w", ErrControlChar)
		}
	}

	return nil
}

// Sentinel errors exported for use in errors.Is and tests.
var (
	ErrEmpty       = errors.New("empty component")
	ErrDot         = errors.New("component is '.'")
	ErrDotDot      = errors.New("component is '..'")
	ErrTraversal   = errors.New("component has '../' prefix")
	ErrAbsolute    = errors.New("component is absolute")
	ErrSeparator   = errors.New("component contains path separator")
	ErrLeadingDot  = errors.New("component has leading dot")
	ErrTooLong     = errors.New("component is too long")
	ErrControlChar = errors.New("component contains control character")
	ErrEscapesRoot = errors.New("path escapes root")
)
