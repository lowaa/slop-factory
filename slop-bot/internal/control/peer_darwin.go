//go:build darwin

package control

import "golang.org/x/sys/unix"

func socketPeer(fd int) (peerCred, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return peerCred{uid: -1}, err
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return peerCred{uid: -1}, err
	}
	return peerCred{uid: int(cred.Uid), pid: pid}, nil
}
