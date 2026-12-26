package serveraccess

import (
	"os"
	"sync/atomic"
)

// sftpHostKeySource is set once at startup and read by every credential check.
var sftpHostKeySource atomic.Pointer[func() string]

// FollowSFTPHostKeySecret makes SFTPHostKeySecret ask source, which reads the
// presence record of the SFTP add-on. The name can change while the process
// runs, because the add-on is installed and changed on its own.
func FollowSFTPHostKeySecret(source func() string) {
	sftpHostKeySource.Store(&source)
}

// SFTPHostKeySecret returns the name of the Secret with the SFTP host key, or
// "" while no SFTP add-on is installed. The credential checks reserve it: the
// name can be one the installer chose. GAMEPLANE_SFTP_HOST_KEY_SECRET names it
// in a process without add-on records.
func SFTPHostKeySecret() string {
	if source := sftpHostKeySource.Load(); source != nil {
		if name := (*source)(); name != "" {
			return name
		}
	}
	return os.Getenv("GAMEPLANE_SFTP_HOST_KEY_SECRET")
}
