package ssdp

import "syscall"

// reuseAddr lets us bind UDP 1900 alongside Windows' own SSDP Discovery
// service (SSDPSRV). Multicast datagrams are delivered to every socket that
// joined the group, so the system service does not swallow M-SEARCH.
func reuseAddr(_, _ string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	})
	if err != nil {
		return err
	}
	return serr
}
