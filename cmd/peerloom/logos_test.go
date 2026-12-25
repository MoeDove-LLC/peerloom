package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// framed is a picture whose margin is see-through.
func framed(t *testing.T, margin int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 100, 80))
	draw.Draw(img, img.Bounds().Inset(margin), image.NewUniform(color.Black), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func put(t *testing.T, name string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLogosCheck(t *testing.T) {
	dir, run := shell(t)
	cfg, d, err := setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for name, body := range map[string][]byte{"aa.png": framed(t, 0), "bb.png": framed(t, 5), "cc.png": []byte("text")} {
		put(t, filepath.Join(cfg.FilesDir(), "logos", name), body)
	}
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (1,'Box Net','a','A','full'),(2,'Good Net','b','B','full'),(3,'Broken Net','c','C','full'),(4,'Lost Net','d','D','full');
		INSERT INTO member_logos (member_id,storage_key,sha256,original_name,width,height,uploaded_at) VALUES (1,'aa.png','x','a',100,80,'x'),(2,'bb.png','x','b',100,80,'x'),(3,'cc.png','x','c',100,80,'x'),(4,'dd.png','x','d',100,80,'x')`); err != nil {
		t.Fatal(err)
	}
	out, err := run(logosCommand(), "", "check")
	if err != nil || !strings.HasPrefix(out, "Box Net: 0%\nBroken Net: not a PNG file") || !strings.Contains(out, "\nLost Net: open ") || strings.Contains(out, "Good") || !strings.HasSuffix(out, "1 of 4 logos have less than 20% transparent edge.\n") {
		t.Errorf("%v\n%s", err, out)
	}
	// A directory needs no installation.
	t.Setenv("PEERLOOM_DATA", filepath.Join(dir, "nowhere"))
	own := t.TempDir()
	put(t, filepath.Join(own, "deep", "x.PNG"), framed(t, 0))
	put(t, filepath.Join(own, "y.png"), framed(t, 1))
	put(t, filepath.Join(own, "z.txt"), []byte("not looked at"))
	if out, err = run(logosCommand(), "", "check", own); err != nil || out != filepath.Join(own, "deep", "x.PNG")+": 0%\n1 of 2 logos have less than 20% transparent edge.\n" {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err = run(logosCommand(), "", "check", filepath.Join(own, "missing")); err == nil {
		t.Error("a directory that is not there")
	}
}

// Logos and the pictures of pages belong into a backup.
func TestBackupTakesPictures(t *testing.T) {
	cfg, d := stocked(t)
	put(t, filepath.Join(cfg.FilesDir(), "logos", "ab.png"), framed(t, 1))
	put(t, filepath.Join(cfg.FilesDir(), "pages", "key"), framed(t, 2))
	sum := func(name string) string { _, s, _ := digest(filepath.Join(cfg.FilesDir(), name)); return s }
	if _, err := d.Exec(`INSERT INTO members (id,name,short_name,display_name,kind) VALUES (5,'Five','five','Five','full'),(6,'Six','six','Six','full');
		INSERT INTO member_logos (member_id,storage_key,sha256,original_name,width,height,uploaded_at) VALUES (5,'ab.png',?1,'a',100,80,'x'),(6,'ab.png',?1,'a',100,80,'x');
		INSERT INTO pages (id,slug,title_en,body_en,min_role,updated_at) VALUES (1,'fees','Fees','x','public','x'); INSERT INTO page_files (page_id,name,media_type,size,sha256,storage_key,uploaded_at) VALUES (1,'plan.png','image/png',1,?2,'key','x')`, sum("logos/ab.png"), sum("pages/key")); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "copy")
	if out, err := runBackup(t.Context(), to); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, name := range []string{"logos/ab.png", "pages/key"} {
		if _, s, err := digest(filepath.Join(to, "files", name)); err != nil || s != sum(name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"logos/ab.png", "pages/key"} {
		if err := os.Remove(filepath.Join(cfg.FilesDir(), name)); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runBackup(t.Context(), to+"2")
	if err == nil || !strings.Contains(out, "the logo of Five, Six was missing") || !strings.Contains(out, `the picture "plan.png" of the page "fees" was missing`) {
		t.Errorf("%v\n%s", err, out)
	}
}
