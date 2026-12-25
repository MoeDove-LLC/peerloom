package routerconf

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// rtrAddress is where the RTR server listens inside the lab's namespace.
const rtrAddress = "185.6.36.1:3323"

// TestLabRTR is not a test: the lab starts this program again inside its
// namespace, and this part then serves the ROAs in DIR/roas (RFC 8210). The
// file starts with a serial number, then holds "prefix maximum-length asn" per
// line. While it does not exist, routers connect but get no answer.
func TestLabRTR(t *testing.T) {
	dir := os.Getenv("PEERLOOM_LAB_RTR")
	if dir == "" {
		t.Skip("the live lab starts this")
	}
	l, err := net.Listen("tcp", rtrAddress)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rtr.up"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		go serveROAs(c, filepath.Join(dir, "roas"))
	}
}

func serveROAs(c net.Conn, file string) {
	defer c.Close()
	type query struct{ version, kind byte }
	queries := make(chan query)
	go func() {
		defer close(queries)
		head := make([]byte, 8)
		for {
			if _, err := io.ReadFull(c, head); err != nil {
				return
			}
			rest := make([]byte, max(8, min(binary.BigEndian.Uint32(head[4:]), 4096))-8)
			if _, err := io.ReadFull(c, rest); err != nil {
				return
			}
			queries <- query{head[0], head[1]}
		}
	}()

	const session = 7
	var version byte
	pdu := func(kind byte, field uint16, body []byte) []byte {
		b := []byte{version, kind}
		b = binary.BigEndian.AppendUint16(b, field)
		b = binary.BigEndian.AppendUint32(b, uint32(8+len(body)))
		return append(b, body...)
	}
	number := func(ns ...uint32) (b []byte) {
		for _, n := range ns {
			b = binary.BigEndian.AppendUint32(b, n)
		}
		return b
	}
	end := func(serial uint32) []byte {
		if version == 0 {
			return pdu(7, session, number(serial))
		}
		return pdu(7, session, number(serial, 3600, 600, 7200)) // refresh, retry, expire
	}
	record := func(announce byte, r roa) []byte {
		kind := byte(4)
		if r.prefix.Addr().Is6() {
			kind = 6
		}
		body := append([]byte{announce, byte(r.prefix.Bits()), byte(r.longest), 0}, r.prefix.Addr().AsSlice()...)
		return pdu(kind, 0, append(body, number(r.asn)...))
	}
	var asked bool  // a query waits for its answer
	var told uint32 // the last serial number that the router heard of
	var held []roa  // what the router has
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case q, open := <-queries:
			if !open {
				return
			}
			version = q.version
			asked = asked || q.kind == 1 || q.kind == 2
			if q.kind == 2 { // the router starts from nothing
				held = nil
			}
		case <-tick.C:
		}
		serial, now := readROAs(file)
		if serial == 0 {
			continue
		}
		var out []byte
		if asked {
			// Only the differences: after "ask again for everything" BIRD
			// waits for its retry time, which is ten minutes.
			out = pdu(3, session, nil)
			for _, r := range held {
				if !slices.Contains(now, r) {
					out = append(out, record(0, r)...)
				}
			}
			for _, r := range now {
				if !slices.Contains(held, r) {
					out = append(out, record(1, r)...)
				}
			}
			out = append(out, end(serial)...)
			asked, told, held = false, serial, now
		} else if told != 0 && told != serial {
			out = pdu(0, session, number(serial)) // something changed
			told = serial
		}
		if _, err := c.Write(out); err != nil {
			return
		}
	}
}

type roa struct {
	prefix  netip.Prefix
	longest int
	asn     uint32
}

func readROAs(file string) (serial uint32, out []roa) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, nil
	}
	first, rest, _ := strings.Cut(string(b), "\n")
	fmt.Sscan(first, &serial)
	for line := range strings.Lines(rest) {
		var r roa
		var prefix string
		if n, _ := fmt.Sscan(line, &prefix, &r.longest, &r.asn); n == 3 {
			r.prefix = netip.MustParsePrefix(prefix)
			out = append(out, r)
		}
	}
	return serial, out
}
