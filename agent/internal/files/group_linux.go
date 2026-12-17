package files

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Modes of new entries in the shared group: the game container runs as
// another uid and reaches them through the group, so the group may write.
// The gosec G302 finding for group-writable modes does not apply: the group
// is the game's own filesystem group.
const (
	sharedFileMode = 0o664
	sharedDirMode  = 0o775
)

// DetectSharedGroup returns the game's filesystem group, or -1. Kubernetes
// adds the pod fsGroup to every container's supplementary groups, and the
// operator sets no other supplementary group, so the agent's one group other
// than its own primary group is the game's. Anything else (none, or several)
// leaves new entries as they were: 0644 files and 0755 folders.
func DetectSharedGroup() int {
	groups, err := unix.Getgroups()
	if err != nil {
		return -1
	}
	return sharedGroupOf(unix.Getgid(), groups)
}

// sharedGroupOf picks the one supplementary group other than primary.
func sharedGroupOf(primary int, groups []int) int {
	shared := -1
	for _, g := range groups {
		if g == primary || g == shared || g == 0 {
			continue
		}
		if shared != -1 {
			return -1
		}
		shared = g
	}
	return shared
}

// shareNew gives an entry the agent has just created the shared group and
// mode. Without a shared group it does nothing. The agent may set the group
// because it is a member; it never changes the owner. A new folder keeps the
// set-group-ID bit it inherited (Kubernetes sets it on fsGroup volumes), so
// what the game creates inside still joins the shared group.
func (h *handler) shareNew(fd int, mode uint32) error {
	if !h.hasSharedGroup {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("stat new entry: %w", err)
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		mode |= st.Mode & unix.S_ISGID
	}
	if err := unix.Fchown(fd, -1, h.sharedGroup); err != nil {
		return fmt.Errorf("set group: %w", err)
	}
	if err := unix.Fchmod(fd, mode); err != nil {
		return fmt.Errorf("set mode: %w", err)
	}
	return nil
}
