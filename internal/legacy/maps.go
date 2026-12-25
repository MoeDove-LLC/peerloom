package legacy

// weatherMaps says what to do about the maps of other programs. The older
// system had them in a PHP file, which is not read.
func (im *importer) weatherMaps() error {
	const enter = "Enter each under Administration, External maps: name, url and height of the list called weathermap. Everybody could see them there; here you choose for each. In the order of their numbers, beginning with 1, they get the same numbers again, and older links such as /weather-map/1 lead to them."
	if im.old == nil || !im.old.has("config") {
		im.rep.Notes = append(im.rep.Notes, "If the older system showed weather maps, they are in its config/ixp_tools.php. "+enter)
		return nil
	}
	if im.old.has("config/ixp_tools.php") {
		im.todo("The older system has a file config/ixp_tools.php. If it showed weather maps, they are in there. %s", enter)
	}
	return nil
}
