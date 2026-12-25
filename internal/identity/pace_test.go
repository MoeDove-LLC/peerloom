package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"peerloom/internal/auth"
	"peerloom/internal/httpx"
)

// ask signs in over HTTP and says how long the answer took.
func (f *fixture) ask(ctx context.Context, h *HTTP, ip, user, password string) (int, time.Duration) {
	r := httptest.NewRequest("POST", "/session", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, user, password))).WithContext(ctx)
	r.RemoteAddr = ip
	w := httptest.NewRecorder()
	at := time.Now()
	httpx.Handler(h.login).ServeHTTP(w, r)
	return w.Code, time.Since(at)
}

func TestRefusedSignInsTakeEquallyLong(t *testing.T) {
	t.Parallel()
	f := setup(t)
	h := &HTTP{Service: f.Service}
	at := time.Now()
	slow, _ := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.DefaultCost+1)
	check := time.Since(at) // about 0.1 seconds, and many times that with -race
	quick, _ := auth.Hash(t.Context(), "correct horse")
	f.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = 1`, string(slow)) // as imported
	f.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = 2`, quick)
	f.DB.Exec(`INSERT INTO users (id,username,email,disabled,password_hash) VALUES (3,'gone','g@example.net',1,?)`, quick)
	f.DB.Exec(`INSERT INTO login_throttle (username, failures, last_failure_at, blocked_until) VALUES ('paused', 5, ?1, ?2)`, stamp(f.clock), stamp(f.clock.Add(time.Minute)))

	// More at once than may hash at once: waiting must not keep a slot.
	names := []string{"Ada", "solo", "nobody", "gone", "paused", "", "Ada", "solo", "nobody", "other", "else", "more"}
	took := make([]time.Duration, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			password := "wrong"
			if name == "gone" {
				password = "correct horse"
			}
			var status int
			if status, took[i] = f.ask(t.Context(), h, fmt.Sprintf("192.0.2.%d:1000", i+1), name, password); status == 200 {
				t.Errorf("%q signed in", name)
			}
		})
	}
	wg.Wait()
	for i, d := range took {
		// Three rounds of four that keep their slots while they wait would take six.
		if d < refusal || check < 250*time.Millisecond && d > 5*time.Second {
			t.Errorf("%q refused after %s, want %s", names[i], d, refusal)
		}
	}
	if status, d := f.ask(t.Context(), h, "192.0.2.1:1000", "Ada", "correct horse"); status != 200 || check < 250*time.Millisecond && d > refusal {
		t.Errorf("the right password: %d after %s", status, d)
	}
}

// Several requests for one name must not queue behind each other: the later ones
// would show how long the check of the first ones took. Those of one address wait
// for the whole answer instead, which takes as long for every name.
func TestParallelGuessesShowNoQueue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	h := &HTTP{Service: f.Service}
	slow, _ := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.DefaultCost+2) // about 0.2 seconds
	f.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = 1`, string(slow))
	took := make([]time.Duration, auth.AtOnce+1)
	var wg sync.WaitGroup
	at := time.Now()
	for i := range took {
		wg.Go(func() { f.ask(t.Context(), h, "192.0.2.1:1000", "Ada", "wrong"); took[i] = time.Since(at) })
	}
	wg.Wait()
	slices.Sort(took)
	if last := took[auth.AtOnce]; took[0] < refusal || last < 2*refusal {
		t.Errorf("answers after %s", took)
	}
	// Going away does not help: the next guess would start when the check is over.
	at = time.Now()
	ctx, leave := context.WithCancel(t.Context())
	for range auth.AtOnce {
		wg.Go(func() { f.ask(ctx, h, "192.0.2.1:1000", "nobody", "wrong") })
	}
	for h.called("192.0.2.1") < auth.AtOnce && time.Since(at) < refusal/2 {
		time.Sleep(time.Millisecond)
	}
	leave()
	if f.ask(t.Context(), h, "192.0.2.1:1000", "nobody", "wrong"); time.Since(at) < 2*refusal {
		t.Errorf("after guesses that were given up: %s", time.Since(at))
	}
	wg.Wait()
}

// called counts those of an address whose turn has come.
func (h *HTTP) called(ip string) int {
	h.seats.mu.Lock()
	defer h.seats.mu.Unlock()
	if l := h.seats.by[ip]; l != nil {
		return len(l.called)
	}
	return 0
}

func TestWaitingSignInsAreLimited(t *testing.T) {
	t.Parallel()
	f := setup(t)
	h := &HTTP{Service: f.Service}
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	var wg sync.WaitGroup
	for i := range seatsEach {
		wg.Go(func() { f.ask(ctx, h, fmt.Sprintf("[2001:db8::%x]:1000", i+1), fmt.Sprint("nobody", i), "wrong") })
	}
	taken := func() int { h.seats.mu.Lock(); defer h.seats.mu.Unlock(); return h.seats.all }
	for i := 0; taken() < seatsEach; i++ {
		if i > 1000 {
			t.Fatalf("%d of %d are waiting", taken(), seatsEach)
		}
		time.Sleep(time.Millisecond)
	}
	// One customer has at least a /64. Being refused here says nothing about the name,
	// and is no attempt either.
	if status, d := f.ask(t.Context(), h, "[2001:db8::ffff]:1", "solo", "correct horse"); status != http.StatusTooManyRequests || d > time.Second {
		t.Errorf("one more from there: %d after %s", status, d)
	}
	var tries int
	if f.DB.QueryRow(`SELECT count(*) FROM login_throttle WHERE username = 'solo'`).Scan(&tries); tries != 0 {
		t.Error("the refused request counted as a failure")
	}
	if status, _ := f.ask(t.Context(), h, "[2001:db8:0:1::1]:1", "Ada", "correct horse"); status != 200 {
		t.Errorf("somebody else: %d", status)
	}
	leave() // whoever still waits for a turn gives the seat back at once, the others when their time is over
	wg.Wait()
	if taken() != 0 || len(h.seats.by) != 0 {
		t.Errorf("%d seats taken, %v", taken(), h.seats.by)
	}
	h.seats.all = seatsAll
	if status, _ := f.ask(t.Context(), h, "192.0.2.77:1", "Ada", "correct horse"); status != http.StatusServiceUnavailable {
		t.Errorf("a full server: %d", status)
	}
}
