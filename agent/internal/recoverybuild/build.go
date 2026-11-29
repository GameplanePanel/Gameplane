// Package recoverybuild identifies the installed game from its primary volume.
package recoverybuild

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

var marker = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}$`)
var steamFilename = regexp.MustCompile(`^appmanifest_([1-9][0-9]{0,9})\.acf$`)
var errAbsentAtOpen = errors.New("build file absent at initial lookup")

// Inspect returns an empty value for a volume without a supported, unambiguous
// installation. Invalid metadata is an error, with no partial identifier.
func Inspect(path string) (string, error) {
	root, err := openAt(unix.AT_FDCWD, path, unix.O_DIRECTORY)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	data, err := readRegular(root, ".gameplane-build-id", 130)
	if err == nil {
		id := string(data)
		if line, ok := strings.CutSuffix(id, "\n"); ok {
			id = strings.TrimSuffix(line, "\r")
		}
		if !marker.MatchString(id) {
			return "", errors.New("invalid .gameplane-build-id")
		}
		return "marker:" + id, nil
	}
	if !errors.Is(err, errAbsentAtOpen) {
		return "", err
	}
	apps, err := openAt(int(root.Fd()), "steamapps", unix.O_DIRECTORY)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = apps.Close() }()
	var name, appID string
	entries := 0
	for {
		names, err := apps.Readdirnames(64)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		entries += len(names)
		if entries > 8192 {
			return "", errors.New("steamapps contains too many entries to identify the installation")
		}
		for _, candidate := range names {
			if !strings.HasPrefix(candidate, "appmanifest_") || !strings.HasSuffix(candidate, ".acf") {
				continue
			}
			match := steamFilename.FindStringSubmatch(candidate)
			if match == nil {
				return "", errors.New("unrecognized Steam app manifest filename")
			}
			if name != "" {
				return "", nil // Several installations; the writer is ambiguous.
			}
			name, appID = candidate, match[1]
		}
	}
	if name == "" {
		return "", nil
	}
	data, err = readRegular(apps, name, 1<<20)
	if err != nil {
		return "", err
	}
	return steamBuild(string(data), appID)
}

func openAt(dirFD int, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|flags, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	if fd < 0 {
		return nil, fmt.Errorf("open %s: %w", name, unix.EBADF)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func readRegular(dir *os.File, name string, limit int64) ([]byte, error) {
	f, err := openAt(int(dir.Fd()), name, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", errAbsentAtOpen, err)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s is not a bounded regular file", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if err := verifyRegular(dir, name, info, int64(len(data))); err != nil {
		return nil, err
	}
	return data, nil
}

func verifyRegular(dir *os.File, name string, info os.FileInfo, sizeRead int64) error {
	// Installers can replace the file atomically without changing our open inode.
	current, err := openAt(int(dir.Fd()), name, 0)
	if err != nil {
		return fmt.Errorf("%s disappeared or changed during inspection: %w", name, err)
	}
	defer func() { _ = current.Close() }()
	linked, err := current.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, linked) || sizeRead != info.Size() || linked.Size() != info.Size() || !linked.ModTime().Equal(info.ModTime()) {
		return fmt.Errorf("%s changed during inspection", name)
	}
	return nil
}

// Steam writes a quoted KeyValues document. Only scalar fields directly in
// AppState describe this application; build IDs in nested depots do not.
var kvToken = regexp.MustCompile(`^(?:"(?:[^"\\\r\n]|\\.)*"|[{}])`)

func steamBuild(document, appID string) (string, error) {
	next := func() string {
		document = strings.TrimLeft(document, " \t\r\n")
		token := kvToken.FindString(document)
		document = document[len(token):]
		return token
	}
	invalid := errors.New("incomplete or invalid Steam AppState")
	if next() != `"AppState"` || next() != "{" {
		return "", invalid
	}
	fields := map[string]string{}
	for depth := 1; depth > 0; {
		key := next()
		if key == "}" {
			depth--
			continue
		}
		if len(key) < 2 {
			return "", invalid
		}
		key = strings.ToLower(key[1 : len(key)-1])
		identityField := depth == 1 && (key == "appid" || key == "buildid" || key == "stateflags")
		value := next()
		if value == "{" {
			if identityField {
				return "", invalid
			}
			depth++
			continue
		}
		if len(value) < 2 {
			return "", invalid
		}
		if identityField {
			if _, duplicate := fields[key]; duplicate {
				return "", invalid
			}
			fields[key] = value[1 : len(value)-1]
		}
	}
	if _, err := strconv.ParseUint(appID, 10, 32); err != nil {
		return "", invalid
	}
	id := fields["buildid"]
	n, err := strconv.ParseUint(id, 10, 64)
	if strings.TrimSpace(document) != "" || fields["appid"] != appID || fields["stateflags"] != "4" ||
		err != nil || n == 0 || strconv.FormatUint(n, 10) != id {
		return "", invalid
	}
	return "steam:" + appID + ":" + id, nil
}
