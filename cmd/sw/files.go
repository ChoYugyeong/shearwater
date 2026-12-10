package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func atomicJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return atomicPrivateFile(path, append(b, '\n'))
}

// Keep an existing identical file unchanged. Publish a complete replacement
// by renaming a private temporary file in the same directory.
func atomicPrivateFile(path string, data []byte) error {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm() == 0o600 {
		if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
			return nil
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".sw-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func checkPrivateDir(dir string, allowMissing bool) error {
	// Validate the existing ancestors before creating anything. A
	// root-owned final directory inside somebody else's writable parent
	// could still be swapped for a symlink. A root-owned sticky /tmp is
	// fine: other users cannot replace the child we own.
	var lineage []string
	for path := dir; ; path = filepath.Dir(path) {
		lineage = append(lineage, path)
		if filepath.Dir(path) == path {
			break
		}
	}
	uid := uint32(os.Geteuid())
	for i := len(lineage) - 1; i >= 0; i-- {
		path := lineage[i]
		info, err := os.Lstat(path)
		if allowMissing && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		owner := info.Sys().(*syscall.Stat_t).Uid
		if !info.IsDir() || (owner != uid && (owner != 0 || i == 0)) ||
			(info.Mode().Perm()&0o022 != 0 && !(i != 0 && owner == 0 && info.Mode()&os.ModeSticky != 0)) {
			return fmt.Errorf("unsafe instance path %s: use owned directories without symlinks or group/other write access", path)
		}
	}
	return nil
}

func privateDir(dir string, create bool) error {
	if err := checkPrivateDir(dir, create); err != nil || !create {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return checkPrivateDir(dir, false)
}

// Preserve the existing log location on hosts where it is safe. On Ubuntu
// WSL, /var/log can be writable by the syslog group, so the default belongs
// under Shearwater's private data directory on that host.
func defaultLogPath(preferred, dataDir string) string {
	if checkPrivateDir(preferred, true) == nil {
		return preferred
	}
	return filepath.Join(dataDir, "log")
}

func readPrivateJSON(path string, dst any) error {
	f, err := openPrivate(path, unix.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return err
	}
	if len(b) > 65536 {
		return fmt.Errorf("managed state file is too large: %s", path)
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return fmt.Errorf("read managed state %s: %w", path, err)
	}
	return nil
}

func openPrivate(path string, flags int) (*os.File, error) {
	fd, err := unix.Open(path, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0o077 != 0 {
		unix.Close(fd)
		return nil, fmt.Errorf("%s must be a private regular file owned by this user", path)
	}
	return os.NewFile(uintptr(fd), path), nil
}

func fileLock(dir, name string) (*os.File, error) {
	f, err := openPrivate(filepath.Join(dir, name), unix.O_CREAT|unix.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, opsError("CONFLICT", "safe", fmt.Sprintf("%s is locked (%v)", filepath.Join(dir, name), err), "finish the other Shearwater operation before retrying")
	}
	return f, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func needRoot(action string) error {
	return opsError("FORBIDDEN", "never", "root is required to "+action, "run inside WSL as root, or use --runtime=none for an API-only instance")
}

// lastLogLine returns the final non-empty line of the server log, bounded and
// printable, so a failed start names its reason without opening the file.
func lastLogLine(path string) string {
	return lastLogLineSince(path, 0)
}

func lastLogLineSince(path string, minOffset int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= minOffset {
		return ""
	}
	start := max(minOffset, info.Size()-4096)
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(f, 4096))
	lines := strings.Split(string(b), "\n")
	line := ""
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "" {
			line = trimmed
			break
		}
	}
	if line == "" {
		return ""
	}
	line = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, line)
	if len(line) > 300 {
		end := 300
		for end > 0 && !utf8.RuneStart(line[end]) {
			end--
		}
		line = line[:end] + "..."
	}
	return line
}
