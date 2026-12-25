//go:build linux

package run

import (
	"errors"
	"golang.org/x/sys/unix"
	"net"
	"os"
	"strconv"
)

func authenticate(conn *net.UnixConn) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var failure error
	err = raw.Control(func(fd uintptr) { peer, failure = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
	if err != nil {
		return err
	}
	if failure != nil {
		return failure
	}
	return verifyPeer(peer.Uid, int(peer.Pid), procExecutable)
}

func verifyPeer(uid uint32, pid int, executablePath func(int) (string, error)) error {
	if uid != uint32(os.Getuid()) {
		return errors.New("IPC peer UID mismatch")
	}
	path, err := executablePath(pid)
	if err != nil || path == "" {
		return errors.New("cannot identify IPC peer")
	}
	return sameExecutable(path)
}

func procExecutable(pid int) (string, error) {
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("empty executable path")
	}
	return path, nil
}

func peerPID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var peer *unix.Ucred
	var failure error
	err = raw.Control(func(fd uintptr) { peer, failure = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
	if err != nil {
		return 0, err
	}
	if failure != nil {
		return 0, failure
	}
	return int(peer.Pid), nil
}
