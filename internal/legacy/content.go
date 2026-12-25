package legacy

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path/filepath"
	"regexp"
	"strconv"

	"peerloom/internal/logo"
)

const (
	logoEdge      = "IXP_FE_LOGOS_REQUIRE_TRANSPARENCY"
	logoEdgeShare = "IXP_FE_LOGOS_TRANSPARENCY_THRESHOLD"
	logoExchange  = "IDENTITY_BIGLOGO"
	// The older system showed the logo of its own project unless told otherwise.
	logoOfProject = "https://www.ixpmanager.org/images/logos/ixp-manager.png"
)

var contentKeys = []string{pagesOff + "LOGO", logoEdge, logoEdgeShare, logoExchange}

// contentSettings carries over whether members have logos. That was off unless
// the .env said otherwise.
func (im *importer) contentSettings() error {
	set := map[string]any{}
	if v, ok := im.env[pagesOff+"LOGO"]; ok && off(v) {
		set["logos"] = true
	}
	if v, ok := im.env[logoEdge]; ok && off(v) {
		set["logosTransparent"] = false
	}
	if v := im.given(logoEdgeShare); v != "" {
		switch share, err := strconv.ParseFloat(v, 64); {
		case err != nil || share > 1:
			im.todo("The older setting %s was no number from 0 to 1 and was ignored. Look at the rules for logos under Settings, Members.", logoEdgeShare)
		case share <= 0:
			set["logosTransparent"] = false
		default:
			set["logosTransparentPercent"] = max(1, int(math.Round(share*100)))
		}
	}
	if address := im.given(logoExchange); address != "" && address != logoOfProject {
		im.todo("The older system showed the logo of the exchange from the address %s (%s). Peerloom does not fetch it. Save the picture as a PNG file and upload it under Settings, Exchange.", address, logoExchange)
	}
	if len(im.ids["logos"]) > 0 && set["logos"] == nil {
		why := "The older system had them switched off"
		if im.env == nil {
			why = "The settings of the older system would have said whether it showed them"
		}
		im.todo("Logos of members came over (%d). %s, so only operators see them here. Switch them on under Settings, Members, if you want them.", len(im.ids["logos"]), why)
	}
	if len(set) == 0 {
		return nil
	}
	return im.setting("members", set)
}

var logoName = regexp.MustCompile(`^[A-Za-z0-9]{2}[A-Za-z0-9._-]*\.png$`)

// logos keep the names of their files, because other websites point at them.
func (im *importer) logos() error {
	newest := map[int64]int64{}
	if err := im.preview("logos", func(r *row) { newest[r.int("customer_id")] = max(newest[r.int("customer_id")], r.int("id")) }); err != nil {
		return err
	}
	missing, stored := 0, map[string]bool{} // older files could belong to several members
	err := im.each("logos", "member_logos", func(r *row) error {
		id, member, name := r.int("id"), r.int("customer_id"), r.text("stored_name")
		r.raw("type", "width", "height") // always the same, and what the file knows better
		switch {
		case !im.known("cust", member):
			return r.skip("belongs to no member")
		case newest[member] != id:
			return r.skip("the member has a newer one")
		case !logoName.MatchString(name):
			return r.skip("the name of its file cannot be used in an address")
		case im.old == nil:
			return r.skip(unasked)
		}
		data, err := im.old.logo(name)
		if errors.Is(err, fs.ErrNotExist) {
			missing++
			return r.skip(gone)
		}
		if err != nil {
			return err
		}
		pic, err := logo.Look(data)
		if err != nil {
			return r.skip("its file is no picture that pages can show")
		}
		if !stored[name] && !im.store.dry {
			if _, err := im.store.write(filepath.Join(im.store.dir, "logos", name), bytes.NewReader(data)); err != nil {
				return err
			}
		}
		stored[name] = true
		who, by := r.opt("uploaded_by"), sql.NullInt64{}
		switch err := im.tx.QueryRowContext(im.ctx, `SELECT id FROM users WHERE username = ? COLLATE NOCASE`, who).Scan(&by); {
		case err == nil:
			who = nil // the account says it
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		return im.put("member_logos", cols{"id": id, "member_id": member, "storage_key": name, "sha256": fmt.Sprintf("%x", sha256.Sum256(data)), "original_name": first(r.text("original_name"), name), "width": pic.Width, "height": pic.Height, "backdrop": pic.Backdrop,
			"uploaded_by": by, "uploaded_by_username": who, "uploaded_at": r.created("created_at", "uploaded_at", "updated_at")})
	})
	if missing > 0 {
		again := "The files lie in public/logos below the top directory of the older installation, beside storage. Copy that directory as well and import again, or upload the logos on the pages of the members."
		if len(stored) > 0 {
			again = "Upload them on the pages of the members."
		}
		im.todo("Logos whose file was not found: %d. These members have none now. %s", missing, again)
	}
	return err
}

// logo reads a file from where the older system served it, beside the storage
// directory.
func (o *oldFiles) logo(name string) ([]byte, error) {
	f, err := o.root.Open(filepath.Join("public", "logos", name[:1], name[1:2], name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, errors.Join(err, fmt.Errorf("the logo %s is not a regular file", name))
	}
	return io.ReadAll(io.LimitReader(f, logo.MaxBytes))
}
