package legacy

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withLogos adds logos to the fixture and, with files, to the installation.
func withLogos(t *testing.T, o *Options, files bool) memory {
	t.Helper()
	src := edgeCases()
	const shared, own, lost = "0beec7b5ea3f0fdbc95d0dd47f3c5bc275da8a33.png", "a94a8fe5ccb19ba61c4c0873d391e987982fbbd3-2.png", "b94a8fe5ccb19ba61c4c0873d391e987982fbbd3-3.png"
	src.defs = append(slices.Clone(src.defs), def{"logos", "id int, customer_id int, type varchar(255), original_name varchar(255), stored_name varchar(255), uploaded_by varchar(255), width int, height int, created_at timestamp, updated_at timestamp", [][]any{
		{1, 2, "WWW80", "older.png", shared, "admin", 200, 80, "2020-01-01 12:00:00", nil}, {2, 2, "WWW80", "Alpha logo.png", own, "admin", 7, 7, "2022-07-01 12:00:00", nil},
		{3, 5, "WWW80", "delta.png", shared, "long.gone", 200, 80, "2015-01-01 12:00:00", nil}, {4, nil, "WWW80", "x.png", own, "admin", 1, 80, nil, nil}, {5, 3, "WWW80", "lost.png", lost, "admin", 1, 80, "2022-07-01 12:00:00", nil},
		{6, 1, "WWW80", "up.png", "../../../.env", "admin", 1, 80, "2022-07-01 12:00:00", nil}, {7, 6, "WWW80", "text.png", "cc00.png", "admin", 1, 80, "2022-07-01 12:00:00", nil}}})
	if !files {
		return src
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 200, 80))); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{shared: b.Bytes(), own: b.Bytes(), "cc00.png": []byte("no picture")} {
		dir := filepath.Join(o.Files, "public", "logos", name[:1], name[1:2])
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

func imported(t *testing.T, files bool, env ...string) (Options, *Report, string) {
	t.Helper()
	o, rep := target(t), &Report{}
	o.Files = oldInstallation(t)
	if err := os.WriteFile(filepath.Join(o.Files, ".env"), []byte(strings.Join(env, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), o, withLogos(t, &o, files), rep); err != nil {
		t.Fatal(err)
	}
	balanced(t, rep)
	return o, rep, text(t, rep)
}

// Logos keep the names of their files, which are part of their address.
func TestLogosComeAlong(t *testing.T) {
	o, rep, out := imported(t, true, "IXP_FE_FRONTEND_DISABLED_LOGO=false", "IXP_FE_LOGOS_TRANSPARENCY_THRESHOLD=0.45", "IDENTITY_BIGLOGO=https://ix.example/our logo.png")
	expect(t, o.DB, "2|2|a94a8fe5ccb19ba61c4c0873d391e987982fbbd3-2.png|Alpha logo.png|200|80|1|-|2022-07-01T12:00:00Z\n3|5|0beec7b5ea3f0fdbc95d0dd47f3c5bc275da8a33.png|delta.png|200|80|-|long.gone|2015-01-01T12:00:00Z",
		`SELECT id, member_id, storage_key, original_name, width, height, uploaded_by, uploaded_by_username, uploaded_at FROM member_logos ORDER BY id`)
	for _, name := range []string{"a94a8fe5ccb19ba61c4c0873d391e987982fbbd3-2.png", "0beec7b5ea3f0fdbc95d0dd47f3c5bc275da8a33.png"} {
		if _, err := os.Stat(filepath.Join(o.Into, "logos", name)); err != nil {
			t.Error(err)
		}
	}
	expect(t, o.DB, "1|1|45", `SELECT value ->> 'logos', coalesce(value ->> 'logosTransparent', 1), value ->> 'logosTransparentPercent' FROM settings WHERE key = 'members'`)
	for _, want := range []string{"belongs to no member", "the member has a newer one", "cannot be used in an address", "no picture that pages can show", "https://ix.example/our logo.png (IDENTITY_BIGLOGO)", "Logos whose file was not found: 1."} {
		if !strings.Contains(out, want) {
			t.Errorf("the report does not say %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "only operators see them here. Switch them on") || len(rep.table("logos").Unused) > 0 {
		t.Errorf("the report:\n%s", out)
	}
}

// Logos were off unless the .env said otherwise.
func TestLogosStayOff(t *testing.T) {
	o, _, out := imported(t, true, "APP_TIMEZONE=UTC", "IDENTITY_BIGLOGO="+logoOfProject)
	expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key = 'members'`)
	if !strings.Contains(out, "Logos of members came over (2)") || strings.Contains(out, "IDENTITY_BIGLOGO") {
		t.Errorf("the report:\n%s", out)
	}
	src := withLogos(t, &o, true)
	o = target(t)
	o.Files = oldInstallation(t)
	if err := os.Remove(filepath.Join(o.Files, ".env")); err != nil {
		t.Fatal(err)
	}
	withLogos(t, &o, true)
	rep := &Report{}
	if err := run(t.Context(), o, src, rep); err != nil || !strings.Contains(text(t, rep), "would have said whether it showed them, so only operators see them here") {
		t.Errorf("without a .env: %v\n%s", err, text(t, rep))
	}
	for env, want := range map[string]string{logoEdge + "=false": "0|-", logoEdgeShare + "=0": "0|-", logoEdgeShare + "=0.001": "-|1", logoEdgeShare + "=1": "-|100"} {
		o, _ := moveWith(t, edgeCases(), env)
		expect(t, o.DB, want, `SELECT value ->> 'logosTransparent', value ->> 'logosTransparentPercent' FROM settings WHERE key = 'members'`)
	}
	if o, out := moveWith(t, edgeCases(), logoEdgeShare+"=lots"); !strings.Contains(out, logoEdgeShare+" was no number from 0 to 1") {
		t.Errorf("the report:\n%s", out)
	} else {
		expect(t, o.DB, "0", `SELECT count(*) FROM settings WHERE key = 'members'`)
	}
}

// Whoever copied only the directory "storage" is told what is missing.
func TestLogosWithoutTheirFiles(t *testing.T) {
	o, _, out := imported(t, false, "IXP_FE_FRONTEND_DISABLED_LOGO=false")
	expect(t, o.DB, "0", `SELECT count(*) FROM member_logos`)
	if !strings.Contains(out, "Logos whose file was not found: 4.") || !strings.Contains(out, "The files lie in public/logos") {
		t.Errorf("the report:\n%s", out)
	}
}

// The same from a real server, with the table of an older release: the column
// with the date had another name there.
func TestLogosFromServer(t *testing.T) {
	o := target(t)
	o.Files = oldInstallation(t)
	src := withLogos(t, &o, true)
	last := &src.defs[len(src.defs)-1]
	last.cols = strings.Replace(last.cols, "created_at timestamp, updated_at timestamp", "uploaded_at datetime, updated_at timestamp", 1)
	cfg, _ := loadInto(t, src, "")
	o.DSN = cfg.FormatDSN()
	rep, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	balanced(t, rep)
	expect(t, o.DB, "2|2|Alpha logo.png|1|-|2022-07-01T11:00:00Z\n3|5|delta.png|-|long.gone|2015-01-01T12:00:00Z",
		`SELECT id, member_id, original_name, uploaded_by, uploaded_by_username, uploaded_at FROM member_logos ORDER BY id`)
	if x := rep.table("logos"); len(x.Unused)+len(x.Warn) > 0 {
		t.Errorf("not read: %v, warnings: %v", x.Unused, x.Warn)
	}
}
