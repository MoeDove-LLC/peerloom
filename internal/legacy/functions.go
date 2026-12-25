package legacy

import "encoding/json"

var functionKeys = []string{pagesOff + "RS_FILTERS", pagesOff + "FILTERED_PREFIXES", pagesOff + "LOOKING_GLASS", pagesOff + "DOCSTORE", pagesOff + "DOCSTORE_CUSTOMER", pagesOff + "APP_PASSWORD"}

// functions closes to members what the older system did not offer them. It
// left rules for the route servers, the filtered routes and the looking glass
// out unless its .env said otherwise, whatever its routers said, so silence
// means closed. Documents were the other way round.
func (im *importer) functions() error {
	closed := func(name string, usually bool) bool {
		v, ok := im.env[pagesOff+name]
		if !ok {
			return usually
		}
		return !off(v)
	}
	set := map[string]any{}
	told := im.env != nil // otherwise one line says it all
	if closed("RS_FILTERS", true) {
		set["memberRules"] = "nobody"
		if told {
			im.todo("Members could not set route-server rules themselves in the older system, so only operators can here. Open it to their managers under Administration, Routing settings.")
		}
	}
	if closed("FILTERED_PREFIXES", true) {
		set["filteredRoutes"] = false
		if told {
			im.todo("Members did not see in the older system which of their routes the route servers keep back, so they do not here. Open it to them under Administration, Routing settings.")
		}
	}
	if closed("LOOKING_GLASS", true) {
		set["lookingGlass"] = false
		if told {
			im.todo("The looking glass was switched off in the older system, so only operators see it here. Open it under Administration, Routing settings; each router then says who may use it.")
		}
	}
	if !told {
		im.todo("The settings of the older system would have said what its members may use. Without them, members cannot set route-server rules, see their filtered routes or use the looking glass, because that was off unless somebody had switched it on. They may use the peering manager and read documents. Compare this with the older system, and change it under Administration, Routing settings, and under Settings, Peering and Documents.")
	}
	for key, v := range set {
		if err := im.settingField("routing", key, v); err != nil {
			return err
		}
	}
	shared, own := closed("DOCSTORE", false), closed("DOCSTORE_CUSTOMER", false)
	switch {
	case shared && own:
		im.todo("Documents were switched off in the older installation, so only operators see them. Open them under Settings, Documents.")
		return im.settingField("documents", "open", false)
	case shared || own:
		what, where := "shared documents", "member_id IS NULL"
		if own {
			what, where = "documents of single members", "member_id IS NOT NULL"
		}
		res, err := im.tx.ExecContext(im.ctx, `UPDATE documents SET min_role = 'operator' WHERE `+where)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			im.todo("The %s were switched off in the older installation, so only operators see those that came over (%d). Choose for each who may read it.", what, n)
		}
	}
	return nil
}

// settingField adds one value to a section that may hold others already.
func (im *importer) settingField(section, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = im.tx.ExecContext(im.ctx, `INSERT INTO settings (key, value) VALUES (?1, json_object(?2, json(?3))) ON CONFLICT (key) DO UPDATE SET value = json_set(value, '$.' || ?2, json(?3))`, section, name, string(b))
	return err
}
