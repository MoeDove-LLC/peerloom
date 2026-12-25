package latency

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"syscall"
	"time"
)

// listen opens a socket for echo requests that needs no privileges. The kernel
// fills in the checksum and the identifier and hands over the replies to it.
func listen(six bool) (*net.UDPConn, error) {
	domain, protocol := syscall.AF_INET, syscall.IPPROTO_ICMP
	if six {
		domain, protocol = syscall.AF_INET6, syscall.IPPROTO_ICMPV6
	}
	fd, err := syscall.Socket(domain, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, protocol)
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return nil, ErrForbidden
	}
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	f := os.NewFile(uintptr(fd), "echo")
	defer f.Close()
	// The kernel then notes when a packet arrived. This program may be woken later.
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TIMESTAMPNS, 1); err != nil {
		return nil, os.NewSyscallError("setsockopt", err)
	}
	c, err := net.FilePacketConn(f)
	if err != nil {
		return nil, err
	}
	return c.(*net.UDPConn), nil
}

// arrived takes the time that passed since the kernel saw the packet from now.
func arrived(extra []byte, now time.Time) time.Time {
	list, _ := syscall.ParseSocketControlMessage(extra)
	for _, m := range list {
		if m.Header.Level == syscall.SOL_SOCKET && m.Header.Type == syscall.SO_TIMESTAMPNS && len(m.Data) >= 16 {
			at := time.Unix(int64(binary.NativeEndian.Uint64(m.Data)), int64(binary.NativeEndian.Uint64(m.Data[8:])))
			if since := now.Sub(at); since > 0 && since < time.Second { // more means that the clock was set
				return now.Add(-since)
			}
		}
	}
	return now
}
