package latency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Element names the element of a target in the configuration of Smokeping. It
// stays what it was, because the files of Smokeping are called like this.
func Element(id int64, family int) string { return fmt.Sprintf("vlanint_%d_ipv%d", id, family) }

// Picture is the address of a picture at Smokeping. Above the targets the
// configuration has one level for infrastructures and one for VLANs, written
// by the exchange.
func Picture(base string, infrastructure, vlan, id int64, family int, period string) string {
	base, _, _ = strings.Cut(base, "?") // as it stands in a browser that shows a target
	return fmt.Sprintf("%s/?displaymode=a;start=now-%s;end=now;target=infra_%d.vlan_%d.%s", strings.TrimRight(base, "/"), period, infrastructure, vlan, Element(id, family))
}

const (
	pictureTime = 15 * time.Second // Smokeping draws when it is asked
	pictureSize = 4 << 20
	goodFor     = 5 * time.Minute // new values do not come more often
	badFor      = 30 * time.Second
	pictures    = 100 // kept at once
)

// Smokeping fetches pictures. However many people look, it is asked for each
// picture once in five minutes, and for no more than four at a time.
type Smokeping struct {
	HTTP http.RoundTripper // nil for the network; set by tests

	once sync.Once
	busy chan struct{}
	mu   sync.Mutex // guards kept
	kept map[string]*picture
}

// picture is one that is here or on its way.
type picture struct {
	here  chan struct{} // closed when the rest is filled in
	until time.Time
	png   []byte
	err   error
}

func (p *picture) old() bool {
	select {
	case <-p.here:
		return !time.Now().Before(p.until)
	default:
		return false
	}
}

func (s *Smokeping) Get(ctx context.Context, address string) ([]byte, error) {
	s.once.Do(func() { s.busy, s.kept = make(chan struct{}, 4), map[string]*picture{} })
	s.mu.Lock()
	p := s.kept[address]
	if p == nil || p.old() {
		if len(s.kept) >= pictures {
			maps.DeleteFunc(s.kept, func(_ string, p *picture) bool { return !p.until.IsZero() })
		}
		p = &picture{here: make(chan struct{})}
		s.kept[address] = p
		go s.fill(p, address) // to the end, even when this reader leaves: others may wait for it
	}
	s.mu.Unlock()
	select {
	case <-p.here:
		return p.png, p.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Smokeping) fill(p *picture, address string) {
	var png []byte
	err := errors.New("too many pictures are waited for")
	select {
	case s.busy <- struct{}{}:
		ctx, cancel := context.WithTimeout(context.Background(), pictureTime)
		png, err = s.fetch(ctx, address)
		cancel()
		<-s.busy
	case <-time.After(pictureTime):
	}
	good := goodFor
	if err != nil {
		good = badFor
		slog.Warn("no picture from Smokeping", "address", address, "err", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p.png, p.err, p.until = png, err, time.Now().Add(good)
	close(p.here)
}

func (s *Smokeping) fetch(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Peerloom")
	req.Header.Set("Accept", "image/png")
	client := &http.Client{Transport: s.HTTP, CheckRedirect: func(next *http.Request, before []*http.Request) error {
		if next.URL.Host != req.URL.Host || len(before) > 3 {
			return errors.New("it leads to " + next.URL.Redacted())
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // the address stands beside it already
		}
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered %s", res.Status)
	}
	png, err := io.ReadAll(io.LimitReader(res.Body, pictureSize+1))
	switch {
	case err != nil:
		return nil, err
	case len(png) > pictureSize:
		return nil, errors.New("the picture is too large")
	case !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")):
		return nil, errors.New("the answer is no PNG picture")
	}
	return png, nil
}
