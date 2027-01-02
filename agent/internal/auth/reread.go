package auth

import (
	"errors"
	"io/fs"
)

// readAttempts is more than a change of the files can use up: each one needs
// a new generation between finding the folder and reading its last file.
const readAttempts = 5

// againIfMissing reads again when a file is not there. Kubernetes removes the
// old generation of a mounted Secret right after it switches to the new one,
// which can be while somebody still reads the old one.
func againIfMissing[T any](read func() (T, error)) (T, error) {
	var got T
	var err error
	for range readAttempts {
		if got, err = read(); !errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	return got, err
}
