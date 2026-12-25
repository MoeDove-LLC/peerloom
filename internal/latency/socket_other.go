//go:build !linux

package latency

import (
	"errors"
	"net"
	"time"
)

// The program still builds elsewhere, for work on the interface.
func listen(bool) (*net.UDPConn, error) { return nil, errors.New("latency is measured on Linux only") }

func arrived(_ []byte, now time.Time) time.Time { return now }
