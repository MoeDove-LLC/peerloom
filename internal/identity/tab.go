package identity

import (
	"fmt"
	"net/http"

	"peerloom/internal/httpx"
)

// TabHeader says whom a page of the interface was loaded for: "5/2" is person 5
// acting for member 2. All tabs of a browser share one session, so by the time
// of a request another tab may have switched it to another member or person.
const TabHeader = "Peerloom-As"

var ErrMemberChanged = &httpx.Error{Status: 409, Code: "member_changed", Message: "Another tab has switched to another member since this page was opened. Nothing was saved"}

// SameTab refuses a request whose page belongs to somebody else than the session
// does now, before anything is read for or written to the wrong member. Requests
// without the header, such as those with an API key and plain links, pass.
func SameTab(next http.Handler) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		as, p := r.Header.Get(TabHeader), From(r.Context())
		if as != "" && p != nil && as != fmt.Sprintf("%d/%d", p.UserID, p.MemberID) {
			return ErrMemberChanged
		}
		next.ServeHTTP(w, r)
		return nil
	})
}
