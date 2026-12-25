// Package latency measures how long the addresses of members take to answer,
// from a machine in the peering LAN, and reports to Peerloom. It needs no
// access to the database. smokeping.go fetches pictures from a Smokeping.
package latency

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Round is how a set of addresses is asked once: each gets Requests echo
// requests, one every Gap. The requests to different addresses are spread over
// the gap, so that neither they nor the replies come in bursts.
type Round struct {
	Requests int
	Gap      time.Duration
	Late     time.Duration // a reply that takes longer counts as lost
}

// Result is how one address answered. Requests that this machine could not send
// do not count; with none sent nothing is known.
type Result struct {
	Sent, Received          int
	Lowest, Median, Highest time.Duration
}

// ErrForbidden means that the kernel lets this user send no echo requests.
var ErrForbidden = errors.New(`this user may not send echo requests. The kernel setting net.ipv4.ping_group_range has to include its group, for IPv6 as well: sudo sysctl -w net.ipv4.ping_group_range="0 2147483647"`)

// stalled is how much too late a request may go out. What is later stays unsent: when
// this machine stood still, there would be a burst of them.
const stalled = time.Second

const packet = 8 + 24 // header, then token, number of the target and number of the request

type echo struct {
	sent time.Time
	took time.Duration // 0 while there is no reply
}

// Run asks all targets and returns the results in their order.
func (r Round) Run(ctx context.Context, targets []netip.Addr) ([]Result, error) {
	var token [8]byte
	rand.Read(token[:])
	echoes := make([]echo, len(targets)*r.Requests)
	var mu sync.Mutex // guards echoes
	var readers sync.WaitGroup
	defer readers.Wait()
	sockets := map[bool]*net.UDPConn{}
	for _, six := range []bool{false, true} {
		if !slices.ContainsFunc(targets, func(a netip.Addr) bool { return a.Is6() == six }) {
			continue
		}
		c, err := listen(six)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		sockets[six] = c
		readers.Go(func() {
			receive(c, six, func(from netip.Addr, body []byte, at time.Time) {
				target, n := binary.BigEndian.Uint64(body[8:]), binary.BigEndian.Uint64(body[16:])
				if [8]byte(body[:8]) != token || target >= uint64(len(targets)) || n >= uint64(r.Requests) || targets[target] != from {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				if e := &echoes[int(target)*r.Requests+int(n)]; !e.sent.IsZero() && e.took == 0 { // the first reply counts
					e.took = max(at.Sub(e.sent), 1)
				}
			})
		})
	}
	start, failed := time.Now(), error(nil)
	for n := range r.Requests {
		for i, to := range targets {
			due := start.Add(r.Gap*time.Duration(n) + r.Gap*time.Duration(i)/time.Duration(len(targets)))
			if err := sleep(ctx, time.Until(due)); err != nil {
				return nil, err
			}
			if time.Since(due) > stalled {
				continue
			}
			b := request(to.Is6(), n*len(targets)+i, token, i, n)
			e := &echoes[i*r.Requests+n]
			mu.Lock() // the reply can be faster than this routine
			e.sent = time.Now()
			mu.Unlock()
			if _, err := sockets[to.Is6()].WriteToUDPAddrPort(b, netip.AddrPortFrom(to, 0)); err != nil {
				mu.Lock()
				e.sent, failed = time.Time{}, err
				mu.Unlock()
			}
		}
	}
	if err := sleep(ctx, r.Late); err != nil {
		return nil, err
	}
	mu.Lock()
	defer mu.Unlock()
	out, sent := make([]Result, len(targets)), 0
	for i := range targets {
		out[i] = r.sum(echoes[i*r.Requests : (i+1)*r.Requests])
		sent += out[i].Sent
	}
	if sent == 0 && failed != nil {
		return nil, fmt.Errorf("no request could be sent: %w", failed)
	}
	if left := len(echoes) - sent; left > 0 {
		slog.Warn("some requests could not be sent; they do not count as lost", "requests", left, "of", len(echoes), "err", cmp.Or(failed, errors.New("this machine stood still")))
	}
	return out, nil
}

func (r Round) sum(echoes []echo) (out Result) {
	var took []time.Duration
	for _, e := range echoes {
		if !e.sent.IsZero() {
			out.Sent++
		}
		if e.took > 0 && e.took <= r.Late {
			took = append(took, e.took)
		}
	}
	if out.Received = len(took); out.Received > 0 {
		slices.Sort(took)
		n := len(took)
		out.Lowest, out.Median, out.Highest = took[0], (took[(n-1)/2]+took[n/2])/2, took[n-1]
	}
	return out
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func request(six bool, sequence int, token [8]byte, target, n int) []byte {
	b := make([]byte, 8, packet)
	if b[0] = 8; six {
		b[0] = 128
	}
	binary.BigEndian.PutUint16(b[6:], uint16(sequence))
	b = append(b, token[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(target))
	return binary.BigEndian.AppendUint64(b, uint64(n))
}

// receive passes on every echo reply until the socket is closed.
func receive(c *net.UDPConn, six bool, found func(from netip.Addr, body []byte, at time.Time)) {
	reply := byte(0)
	if six {
		reply = 129
	}
	b, extra := make([]byte, 1500), make([]byte, 128)
	for {
		n, more, _, from, err := c.ReadMsgUDPAddrPort(b, extra)
		now := time.Now()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil || n < packet || b[0] != reply {
			continue // such as a message that an address cannot be reached
		}
		found(from.Addr().Unmap().WithZone(""), b[8:n], arrived(extra[:more], now))
	}
}

// near tells which addresses are in a network this machine is connected to.
// Through a router the way to it would be measured as well.
func near() (func(netip.Addr) bool, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var networks []netip.Prefix
	for _, i := range all {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagRunning == 0 { // without a cable nobody would seem to answer
			continue
		}
		list, err := i.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				networks = append(networks, p.Masked())
			}
		}
	}
	return func(a netip.Addr) bool {
		return slices.ContainsFunc(networks, func(p netip.Prefix) bool { return p.Contains(a) })
	}, nil
}
