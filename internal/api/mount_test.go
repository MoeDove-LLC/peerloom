package api

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/identity"
)

// onceRouter complains when an address is registered twice. chi would keep the
// later handler without a word.
type onceRouter struct {
	chi.Router
	t    *testing.T
	seen map[string]bool
}

func (o onceRouter) With(m ...func(http.Handler) http.Handler) chi.Router {
	return onceRouter{o.Router.With(m...), o.t, o.seen}
}

func (o onceRouter) note(method, path string) {
	if o.seen[method+path] {
		o.t.Errorf("%s %s is registered twice", method, path)
	}
	o.seen[method+path] = true
}

func (o onceRouter) Method(method, path string, h http.Handler) {
	o.note(method, path)
	o.Router.Method(method, path, h)
}

func (o onceRouter) Handle(path string, h http.Handler) {
	o.note("any ", path)
	o.Router.Handle(path, h)
}

func TestAddressesAreRegisteredOnce(t *testing.T) {
	a := &API{ID: &identity.HTTP{Service: &identity.Service{}}}
	for _, mount := range []func(chi.Router){a.Mount, a.MountMachine, a.MountLinks} {
		seen := map[string]bool{}
		mount(onceRouter{chi.NewRouter(), t, seen})
		if len(seen) == 0 {
			t.Error("nothing registered")
		}
	}
}
