//go:build linux

package control

import "golang.org/x/sys/unix"

func socketPeer(fd int) (peerCred, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return peerCred{uid: -1}, err
	}
	return peerCred{uid: int(cred.Uid), pid: int(cred.Pid)}, nil
}
