package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"peerloom/internal/httpx"
)

// membersRoutes registers members, their contacts, tags and notes, and the
// public directory. Handlers in the viewer and manager groups still check
// which member the data belongs to.
func (a *API) membersRoutes(operator, manager, viewer, public chi.Router) {
	withID := func(h func(http.ResponseWriter, *http.Request, int64) error) httpx.Handler {
		return func(w http.ResponseWriter, r *http.Request) error {
			id, err := idParam(r)
			if err != nil {
				return err
			}
			return h(w, r, id)
		}
	}

	handle(operator, "GET", "/members", a.membersList)
	handle(operator, "GET", "/members.csv", a.membersCSV)
	handle(operator, "POST", "/members", a.membersCreate)
	handle(operator, "GET", "/members/options", a.membersOptions)
	handle(operator, "GET", "/members/checks", a.membersChecks)
	handle(operator, "GET", "/members/peeringdb", a.membersPeeringDB)
	handle(operator, "GET", "/members/{id}", withID(a.membersOne))
	handle(operator, "POST", "/members/{id}/peeringdb", withID(a.membersCompare))
	handle(operator, "PATCH", "/members/{id}", a.membersUpdate)
	handle(operator, "DELETE", "/members/{id}", a.membersDelete)
	handle(operator, "GET", "/members/{id}/offboarding", a.membersOffboarding)
	handle(operator, "GET", "/members/{id}/activity", a.membersActivity)
	a.membersTagRoutes(operator)

	handle(viewer, "GET", "/members/{id}/notes", a.membersNotes)
	handle(viewer, "POST", "/members/{id}/notes/read", a.membersNotesRead)
	handle(operator, "POST", "/members/{id}/notes", a.membersNoteCreate)
	handle(operator, "PUT", "/member-notes/{id}", a.membersNoteUpdate)
	handle(operator, "DELETE", "/member-notes/{id}", a.membersNoteDelete)

	handle(manager, "GET", "/contacts", a.membersContacts)
	handle(manager, "GET", "/contacts.csv", a.membersContactsCSV)
	handle(manager, "POST", "/contacts", a.membersContactCreate)
	handle(manager, "PUT", "/contacts/{id}", a.membersContactUpdate)
	handle(manager, "DELETE", "/contacts/{id}", a.membersContactDelete)
	handle(manager, "GET", "/contact-groups", a.membersGroups)
	handle(operator, "POST", "/contact-groups", func(w http.ResponseWriter, r *http.Request) error { return a.membersSaveGroup(w, r, 0) })
	handle(operator, "POST", "/contact-groups/defaults", a.membersGroupDefaults)
	handle(operator, "PUT", "/contact-groups/{id}", withID(a.membersSaveGroup))
	handle(operator, "DELETE", "/contact-groups/{id}", a.membersGroupDelete)

	handle(viewer, "GET", "/portal/member", a.membersOwn)
	handle(manager, "PATCH", "/portal/member", a.membersOwnUpdate)

	handle(public, "GET", "/public/members", a.membersDirectory)
	handle(public, "GET", "/public/members/{shortName}", a.membersDirectoryEntry)
	handle(viewer, "GET", "/directory/{shortName}/contact", a.membersDirectoryContact)
}
