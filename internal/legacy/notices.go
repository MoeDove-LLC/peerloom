package legacy

import (
	"errors"
	"html"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	skinName   = "VIEW_SKIN"
	rulesDelay = "IXP_FE_RS_FILTERS_TIME_TO_LIVE" // told members when their rules take effect
)

var noticeKeys = []string{skinName, rulesDelay}

// skinNotices are the files of a skin whose text has a place among the notices.
var skinNotices = []struct{ file, place, called string }{
	{"dashboard/dashboard-info", "home", "Home page of members"},
	{"rs-filter/introduction", "rules", "Route server rules"},
	{"layer2-address/customer-edit-msg", "macs", "MAC addresses"},
	{"layouts/footer-content", "footer", "Footer"},
}

// skinMenus are the files of a skin with links in the menu.
var skinMenus = []string{"layouts/header-documentation", "layouts/staff-links"}

// notices takes over what the exchange had written on pages. The texts of a
// skin were HTML for other pages, so they stay switched off until somebody has
// looked at them, and only operators see its links.
func (im *importer) notices() error {
	delay := markdownOf(im.given(rulesDelay))
	came, code := []string{}, []string{} // places that got a text, files that hold a program
	skin := im.given(skinName)
	if skin == "placeholder" { // an empty one
		skin = ""
	}
	skin = strings.TrimPrefix(path.Clean("/"+skin), "/") // never above the skins
	if skin != "" {
		if st, err := im.old.root.Stat(path.Join("resources/skins", skin)); err != nil || !st.IsDir() {
			skin = "" // ownTemplates says that it is missing
		}
	}
	for _, x := range skinNotices {
		raw := im.readSkin(skin, x.file)
		if strings.Contains(raw, program) { // which decides what the text says
			code, raw = append(code, x.file), ""
		}
		if x.place == "footer" {
			raw = ownLine.ReplaceAllString(raw, " ")
		}
		text, on := markdownOf(raw), false
		if x.place == "rules" && delay != "" {
			on = text == ""
			text = strings.TrimSpace(delay + "\n\n" + text)
		}
		longest := 10_000
		if x.place == "footer" {
			longest, text = 300, strings.Join(strings.Fields(text), " ")
		}
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(text) > longest {
			im.todo("The text of resources/skins/%s/%s.foil.php is too long for its place here, so it was left out. Write a shorter one under Administration, Notices and links.", skin, x.file)
			continue
		}
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE notices SET `+spoken("text", text)+` = ?, shown = ?, updated_at = ? WHERE place = ?`, text, on, im.now.UTC().Format(time.RFC3339), x.place); err != nil {
			return err
		}
		if !on {
			came = append(came, x.called)
		} else {
			im.rep.Notes = append(im.rep.Notes, "What the older system told members about when their rules for the route servers take effect stands above those rules here as well. Change it under Administration, Notices and links.")
		}
	}
	if len(came) > 0 {
		im.todo("Texts from the skin %q came over and are switched off: %s. Look at them under Administration, Notices and links, and switch on what is still right.", skin, strings.Join(came, ", "))
	}
	links, lost := 0, []string{}
	for _, file := range skinMenus {
		for _, l := range linksOf(im.readSkin(skin, file)) {
			if l.label == "" || !leadsOn(l.url) || utf8.RuneCountInString(l.label) > 60 || len(l.url) > 500 {
				lost = append(lost, cut(strings.ReplaceAll(first(l.label, l.url), program, "…"), 60))
				continue
			}
			links++
			if err := im.put("menu_links", cols{spoken("label", l.label): l.label, "url": l.url, "min_role": "operator", "position": links}); err != nil {
				return err
			}
		}
	}
	if links > 0 {
		im.todo("Links that the skin %q had put into the menu came over: %d. Only operators see them until you choose who does, under Administration, Notices and links.", skin, links)
	}
	if len(lost) > 0 {
		im.todo("Links in the menu of the skin %q whose name or address cannot be used here: %s. Add them again under Administration, Notices and links.", skin, strings.Join(lost, ", "))
	}
	if len(code) > 0 {
		im.todo("These texts of the skin %q hold a program and were left out: %s. Write them again under Administration, Notices and links.", skin, strings.Join(code, ", "))
	}
	return nil
}

// spoken picks the column for the language a text seems to be in.
func spoken(column, text string) string {
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		return column + "_zh"
	}
	return column + "_en"
}

// readSkin reads one file of a skin, or nothing where the skin has none. A lost
// text is no reason to stop an import: it could be a link to a file elsewhere.
func (im *importer) readSkin(skin, file string) string {
	if skin == "" {
		return ""
	}
	name := path.Join("resources/skins", skin, file+".foil.php")
	f, err := im.old.root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	var b []byte
	if err == nil {
		defer f.Close()
		b, err = io.ReadAll(io.LimitReader(f, 1<<20))
	}
	if err != nil {
		im.todo("%s could not be read, so nothing of it came over: %v. Write it again here.", name, err)
		return ""
	}
	return skinCode.ReplaceAllStringFunc(strings.ToValidUTF8(string(b), ""), func(s string) string {
		if skinRemark.ReplaceAllString(s, "") == "" {
			return ""
		}
		return program
	})
}

const program = "\x00" // stands where PHP was

var (
	skinCode   = regexp.MustCompile(`(?s)<\?.*?(\?>|\z)`)
	skinRemark = regexp.MustCompile(`(?s)^<\?(php)?|\?>$|/\*.*?\*/|//[^\n]*|#[^\n]*|\s`)
	htmlTag    = regexp.MustCompile(`(?is)<!--.*?-->|<script\b.*?</script\s*>|<style\b.*?</style\s*>|<(/?)([a-z][a-z0-9]*)\b((?:"[^"]*"|'[^']*'|[^'">])*)>`)
	htmlLink   = regexp.MustCompile(`(?is)<a\b((?:"[^"]*"|'[^']*'|[^'">])*)>(.*?)</a\s*>`)
	htmlHref   = regexp.MustCompile(`(?is)(?:^|\s)href\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	ownLine    = regexp.MustCompile(`(?i)</?(br|li|h[1-6])\b[^>]*>`) // what a footer of one line has no room for
	plainMarks = regexp.MustCompile("[\\\\`*_\\[\\]<]")
	blankLines = regexp.MustCompile(`\n{3,}`)
	webAddress = regexp.MustCompile(`(?i)^(https?://[^/\s@\\]+(/|\?|#|$)|mailto:[^\s@]+@[^\s@]+$|/([^/\\]|$))`)
)

func hrefOf(attributes string) string {
	m := htmlHref.FindStringSubmatch(attributes)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(m[1] + m[2] + m[3]))
}

// leadsOn says whether a link of a text or of the menu may have this address.
func leadsOn(address string) bool {
	return webAddress.MatchString(address) && !strings.ContainsAny(address, " <>\"\\\n"+program) && (address[0] != '/' || !strings.Contains(address, "//"))
}

type skinLink struct{ label, url string }

func linksOf(raw string) (out []skinLink) {
	for _, m := range htmlLink.FindAllStringSubmatch(raw, -1) {
		label := strings.Join(strings.Fields(html.UnescapeString(htmlTag.ReplaceAllString(m[2], " "))), " ")
		if url := hrefOf(m[1]); url != "#" && url != "" { // what opens the menu itself
			if strings.Contains(label, program) {
				label = ""
			}
			out = append(out, skinLink{label, url})
		}
	}
	return out
}

// markdownOf keeps of HTML what notices can show: words, paragraphs, headings,
// lists, emphasis and links.
func markdownOf(raw string) string {
	b := &strings.Builder{}
	type open struct {
		tag, href string
		at        int
	}
	var stack []open
	say := func(s string) {
		b.WriteString(plainMarks.ReplaceAllString(htmlSpace.ReplaceAllString(html.UnescapeString(s), " "), `\$0`))
	}
	// around puts marks on both sides of the words since at, not of their spaces.
	around := func(at int, before, after string) {
		all := b.String()
		words := strings.TrimSpace(all[at:])
		if words == "" {
			return
		}
		left, right, _ := strings.Cut(all[at:], words)
		b.Reset()
		b.WriteString(all[:at] + left + before + words + after + right)
	}
	from := 0
	for _, m := range htmlTag.FindAllStringSubmatchIndex(raw, -1) {
		say(raw[from:m[0]])
		if from = m[1]; m[4] < 0 { // a comment, a script or a style
			continue
		}
		end, tag := raw[m[2]:m[3]] == "/", strings.ToLower(raw[m[4]:m[5]])
		switch tag {
		case "a", "b", "strong", "em", "i":
			if !end {
				stack = append(stack, open{tag, hrefOf(raw[m[6]:m[7]]), b.Len()})
				continue
			}
			i := len(stack) - 1
			for i >= 0 && stack[i].tag != tag {
				i--
			}
			if i < 0 {
				continue
			}
			x := stack[i]
			stack = stack[:i]
			switch {
			case tag == "a" && leadsOn(x.href):
				around(x.at, "[", "](<"+x.href+">)")
			case tag == "b" || tag == "strong":
				around(x.at, "**", "**")
			case tag == "em" || tag == "i":
				around(x.at, "*", "*")
			}
		case "br":
			b.WriteString("\\\n")
		case "li":
			if !end {
				b.WriteString("\n- ")
			}
		case "h1", "h2", "h3", "h4", "h5", "h6":
			b.WriteString("\n\n")
			if !end {
				b.WriteString(strings.Repeat("#", int(tag[1]-'0')) + " ")
			}
		case "td", "th":
			b.WriteString(" ")
		default:
			if slices.Contains(htmlBlocks, tag) {
				b.WriteString("\n\n")
			}
		}
	}
	say(raw[from:])
	lines := strings.Split(b.String(), "\n")
	for i, l := range lines {
		if lines[i] = strings.TrimSpace(l); strings.Trim(lines[i], "-#\\ ") == "" {
			lines[i] = "" // an item, a heading or a break without words
		}
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

var (
	htmlSpace  = regexp.MustCompile(`\s+`)
	htmlBlocks = []string{"p", "div", "section", "article", "ul", "ol", "table", "tr", "blockquote", "pre", "hr", "footer", "header", "nav"}
)
