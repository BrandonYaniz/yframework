// Package server implements yFramework's HTTP-over-UNIX-domain-socket adapter,
// ownership-safe stale-socket handling, Go 1.25+ cross-origin CSRF protection,
// readiness gating, identity extraction, and route-to-action-to-renderer dispatch.
package server

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	yerrors "github.com/BrandonYaniz/yframework/errors"
)

// UnixListener wraps a bound Unix domain socket listener with ownership-safe cleanup.
type UnixListener struct {
	net.Listener
	path string
	info os.FileInfo
}

// BindUnixSocket safely validates and binds a Unix domain socket at socketPath.
//
// If socketPath already exists:
//   - If it is not a Unix socket (e.g. regular file/dir), startup fails immediately.
//   - If a non-destructive dial succeeds (live listener), startup fails immediately.
//   - Only if confirmed stale (ECONNREFUSED) is the old socket entry unlinked.
func BindUnixSocket(socketPath, modeStr string) (*UnixListener, error) {
	if socketPath == "" {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, "server unix socket path is required")
	}

	parent := filepath.Dir(socketPath)
	pInfo, err := os.Stat(parent)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, fmt.Sprintf("unix socket parent directory %q is inaccessible", parent))
	}
	if !pInfo.IsDir() {
		return nil, yerrors.New(yerrors.CodeConfigInvalid, fmt.Sprintf("unix socket parent %q is not a directory", parent))
	}

	if existing, err := os.Lstat(socketPath); err == nil {
		if existing.Mode()&os.ModeSocket == 0 {
			return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("refusing to remove non-socket file at %q", socketPath))
		}
		conn, dialErr := net.DialTimeout("unix", socketPath, 300*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil, yerrors.New(yerrors.CodeConflict, fmt.Sprintf("unix socket %q is actively in use by another live process", socketPath))
		}
		if !isStaleSocketErr(dialErr) {
			return nil, yerrors.Wrap(dialErr, yerrors.CodeConflict, fmt.Sprintf("unix socket %q state is ambiguous; refusing to unlink", socketPath))
		}
		if err := os.Remove(socketPath); err != nil {
			return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed removing stale unix socket %q", socketPath))
		}
	} else if !os.IsNotExist(err) {
		return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed inspecting unix socket path %q", socketPath))
	}

	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed binding unix socket %q", socketPath))
	}

	if modeStr != "" {
		perm, err := strconv.ParseUint(modeStr, 8, 32)
		if err != nil {
			_ = ln.Close()
			_ = os.Remove(socketPath)
			return nil, yerrors.Wrap(err, yerrors.CodeConfigInvalid, fmt.Sprintf("invalid socket mode %q", modeStr))
		}
		if err := os.Chmod(socketPath, os.FileMode(perm)); err != nil {
			_ = ln.Close()
			_ = os.Remove(socketPath)
			return nil, yerrors.Wrap(err, yerrors.CodeInternal, fmt.Sprintf("failed setting mode on unix socket %q", socketPath))
		}
	}

	boundInfo, err := os.Lstat(socketPath)
	if err != nil {
		_ = ln.Close()
		return nil, yerrors.Wrap(err, yerrors.CodeInternal, "failed statting bound unix socket")
	}

	return &UnixListener{
		Listener: ln,
		path:     socketPath,
		info:     boundInfo,
	}, nil
}

// Close closes the listener and unlinks socketPath ONLY if it still refers to the
// exact inode created by this listener (ownership-safe cleanup).
func (u *UnixListener) Close() error {
	if u == nil {
		return nil
	}
	closeErr := u.Listener.Close()
	if cur, err := os.Lstat(u.path); err == nil && u.info != nil && os.SameFile(u.info, cur) {
		_ = os.Remove(u.path)
	}
	return closeErr
}

func isStaleSocketErr(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT)
}
