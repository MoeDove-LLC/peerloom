package legacy

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// skinContent are the pages that an exchange wrote for visitors (0), members (1),
// their managers (2) or operators (3).
var skinContent = regexp.MustCompile(`^content/([0-3])/([a-z0-9][a-z0-9_-]{0,63})$`)

// skinPage takes over the text of such a page. Only operators see it, and it is
// in no menu, until somebody has read it. ok is false where a program decides
// what the page says, or where nothing is left of it.
func (im *importer) skinPage(skin, file, name string) (ok bool, err error) {
	raw := im.readSkin(skin, file)
	text := markdownOf(raw)
	if strings.Contains(raw, program) || text == "" || utf8.RuneCountInString(text) > 100_000 {
		return false, nil
	}
	title := name
	if first, rest, _ := strings.Cut(text, "\n"); strings.HasPrefix(first, "#") && utf8.RuneCountInString(first) <= 100 {
		title, text = strings.TrimSpace(strings.TrimLeft(first, "#")), strings.TrimSpace(rest)
	}
	return true, im.put("pages", cols{"slug": name, spoken("title", text): title, spoken("body", text): text, "min_role": "operator", "in_menu": 0, "updated_at": im.now.UTC().Format(time.RFC3339)})
}
