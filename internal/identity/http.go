package identity

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
	"peerloom/internal/settings"
)

type ctxKey struct{}

// From returns the signed-in principal, or nil for an anonymous request.
func From(ctx context.Context) *Principal { p, _ := ctx.Value(ctxKey{}).(*Principal); return p }

type HTTP struct {
	*Service
	Secure  bool
	Proxies []netip.Prefix // peers whose X-Forwarded-For is believed
	seats   seats
}

func (h *HTTP) cookie() string {
	if h.Secure {
		return "__Host-peerloom"
	}
	return "peerloom"
}

func (h *HTTP) setCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: h.cookie(), Value: token, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: h.Secure, SameSite: http.SameSiteLaxMode})
}

// Load attaches the principal when the cookie is valid. Routes decide with
// Require whether one is needed.
func (h *HTTP) Load(next http.Handler) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if c, err := r.Cookie(h.cookie()); err == nil && c.Value != "" {
			p, err := h.Resolve(r.Context(), c.Value)
			switch {
			case err == nil:
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, p))
			case err == ErrSignedOut:
				h.setCookie(w, "", -1)
			default:
				return err
			}
		}
		next.ServeHTTP(w, r)
		return nil
	})
}

// Require admits principals with at least the role and a complete sign-in.
func Require(role Role) func(http.Handler) http.Handler { return require(role, false) }

// RequireForSetup also admits people whose role asks for two-step sign-in that
// they have yet to turn on. It belongs on the routes for doing so only.
func RequireForSetup(role Role) func(http.Handler) http.Handler { return require(role, true) }

func require(role Role, setup bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
			p := From(r.Context())
			switch {
			case p == nil && sentKey(r) != "" && r.Header.Get(TabHeader) == "": // to a page, a proxy in front may have added a token
				return errKeyNotHere
			case p == nil:
				return ErrSignedOut
			case p.Pending:
				return &httpx.Error{Status: 401, Code: "second_factor_required", Message: "Enter your authenticator code to continue"}
			case p.Setup && !setup:
				return ErrSetup
			case !p.Role.AtLeast(role):
				return &httpx.Error{Status: 403, Code: "forbidden", Message: "You do not have permission to do that"}
			}
			next.ServeHTTP(w, r)
			return nil
		})
	}
}

func (h *HTTP) Mount(r chi.Router) {
	r.Method("GET", "/session", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		// The pages before signing in name the exchange, and this is what they ask for first.
		x, err := settings.ReadExchange(r.Context(), h.DB)
		if err != nil {
			return err
		}
		mark, err := settings.ExchangeLogo(r.Context(), h.DB)
		if err != nil {
			return err
		}
		return httpx.JSON(w, 200, map[string]any{"principal": From(r.Context()), "site": x.SiteName, "logo": mark})
	}))
	r.Method("POST", "/session", httpx.Handler(h.login))
	r.Method("DELETE", "/session", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if p := From(r.Context()); p != nil {
			if err := h.Logout(r.Context(), p); err != nil {
				return err
			}
		}
		h.setCookie(w, "", -1)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	r.Method("POST", "/session/second-factor", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		p := From(r.Context())
		if p == nil {
			return ErrSignedOut
		}
		var in struct{ Code string }
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		if err := h.SecondFactor(r.Context(), p, in.Code); err != nil {
			return err
		}
		p.Pending = false
		return httpx.JSON(w, 200, map[string]any{"principal": p})
	}))
	r.With(Require(Viewer)).Method("PUT", "/session/member", httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		var in struct{ MemberID int64 }
		if err := httpx.Decode(w, r, &in); err != nil {
			return err
		}
		if err := h.SwitchMember(r.Context(), From(r.Context()), in.MemberID); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
}

func (h *HTTP) login(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Username, Password string
		Remember           bool
		Language           string // of the page
		MemberID           int64  // the page belongs to, when somebody signs in on top of it
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		return err
	}
	ip := h.ClientIP(r)
	leave, err := h.seats.take(r.Context(), ip)
	if err != nil {
		return err
	}
	defer leave()
	began := time.Now()
	token, p, err := h.Login(r.Context(), Attempt{Username: in.Username, Password: in.Password, Remember: in.Remember, IP: ip, UserAgent: r.UserAgent(), Language: in.Language, Member: in.MemberID})
	if err != nil {
		time.Sleep(time.Until(began.Add(refusal))) // see seats: also when the visitor has gone
		return err
	}
	age := 0
	if in.Remember {
		age = int(remembered.Seconds())
	}
	h.setCookie(w, token, age)
	return httpx.JSON(w, 200, map[string]any{"principal": p})
}

// EnterPeeringDB signs in the person whom PeeringDB has vouched for. A session
// that this browser still has gives way: it is their own, somebody typed a
// password without the code that belongs to it, or the person came to take over.
func (h *HTTP) EnterPeeringDB(w http.ResponseWriter, r *http.Request, user, member int64, language string) error {
	token, _, err := h.LoginPeeringDB(r.Context(), user, Attempt{Member: member, Language: language, IP: h.ClientIP(r), UserAgent: r.UserAgent()})
	if err != nil {
		return err
	}
	if p := From(r.Context()); p != nil && p.digest != "" {
		if err := h.Logout(r.Context(), p); err != nil {
			return err
		}
	}
	h.setCookie(w, token, 0)
	return nil
}

// ClientIP walks X-Forwarded-For from the right and stops at the first hop we
// do not trust, because everything left of it can be forged.
func (h *HTTP) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap()
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && h.trusted(ip); i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		ip = next.Unmap()
	}
	return ip.WithZone("").String()
}

func (h *HTTP) trusted(ip netip.Addr) bool {
	for _, p := range h.Proxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}
