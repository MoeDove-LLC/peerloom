package identity

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
)

// refusal is how long a refused sign-in takes, whatever the reason. Without it
// the time would tell which names exist: an unknown one costs as much as a
// password that was chosen here, about 40 ms, but one from the older system up to
// 0.8 seconds, and 1.3 on a busy machine.
const refusal = 2 * time.Second

// Every sign-in that is being checked or waits has a seat. They are given out
// before anybody looks at the name, so being turned away tells nothing, and
// nobody can fill the memory with requests that wait.
const (
	seatsEach = 20 // for one address
	seatsAll  = 500
)

// seats also calls up the people of one address: only as many at a time as there
// are hashes at once, each until the time is over, even if they have gone away.
// Otherwise the last of several guesses would wait for the check of the first
// ones, and show how long it took.
// Guesses from many addresses at once can still notice each other.
type seats struct {
	mu  sync.Mutex
	all int
	by  map[string]*line
}

var errBusy = &httpx.Error{Status: 503, Code: "sign_in_busy", Message: "Too many people are signing in right now. Try again in a moment"}

type line struct {
	seats  int
	called chan struct{}
}

func (s *seats) take(ctx context.Context, ip string) (leave func(), err error) {
	l, err := s.sit(Source(ip))
	if err != nil {
		return nil, err
	}
	select {
	case l.called <- struct{}{}:
		return func() { <-l.called; s.rise(Source(ip)) }, nil
	case <-ctx.Done():
		s.rise(Source(ip))
		return nil, errBusy // nobody reads it, unless it took a minute
	}
}

func (s *seats) sit(ip string) (*line, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.by[ip]
	switch {
	case l != nil && l.seats >= seatsEach:
		return nil, &httpx.Error{Status: 429, Code: "too_many_requests", Message: "Too many requests from this address. Try again later"}
	case s.all >= seatsAll:
		return nil, errBusy
	}
	if s.by == nil {
		s.by = map[string]*line{}
	}
	if l == nil {
		l = &line{called: make(chan struct{}, auth.AtOnce)}
		s.by[ip] = l
	}
	s.all++
	l.seats++
	return l, nil
}

func (s *seats) rise(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.all--
	if l := s.by[ip]; l.seats > 1 {
		l.seats--
	} else {
		delete(s.by, ip)
	}
}

// Source is what limits for one visitor count by: the address, or the /64 that
// one IPv6 customer has at least to pick addresses from.
func Source(ip string) string {
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip
}
