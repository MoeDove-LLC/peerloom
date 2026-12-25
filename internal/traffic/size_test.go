package traffic

import (
	"math"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"
)

// TestSize fills a few series for as long as rows are kept and measures how
// much room one takes. The number in docs/conventions.md comes from here.
func TestSize(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	empty, err := s.Size(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const series = 8
	random := rand.New(rand.NewPCG(1, 2))
	end := closed(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).Unix(), 86400)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rows := 0
	for i := range int64(series) {
		if _, err := tx.Exec(`INSERT INTO subjects (id, kind, ref) VALUES (?, 'member', ?)`, i+1, i+1); err != nil {
			t.Fatal(err)
		}
		for _, step := range Steps {
			keep := step.Keep
			if keep == 0 {
				keep = 5 * 365 * day
			}
			for at := end - int64(keep/time.Second) + step.Seconds; at <= end; at += step.Seconds {
				bytes := 4e8 * (1.2 + math.Sin(float64(at)/86400*2*math.Pi)) * random.Float64()
				v := []any{i + 1, at}
				if step.Seconds != slot {
					v = append(v, step.Seconds/slot)
				}
				v = append(v, 2, 2)
				for range map[bool]int{true: 1, false: 2}[step.Seconds == slot] {
					for i, x := range []float64{bytes, bytes / 2, bytes / 700, bytes / 900, random.Float64() * 4, random.Float64() * 30, 0, 0, 0, max(0, random.Float64()-0.9)} {
						v = append(v, int64(x*Category(i/2).scale()))
					}
				}
				marks := "?"
				for range len(v) - 1 {
					marks += ",?"
				}
				if _, err := tx.Exec(`INSERT INTO `+step.table+` VALUES (`+marks+`)`, v...); err != nil {
					t.Fatal(err)
				}
				rows++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	full, err := s.Size(ctx)
	if err != nil {
		t.Fatal(err)
	}
	each := float64(full-empty) / series
	t.Logf("%d rows and %.2f MB for each series after five years, %.0f bytes a row; 1600 series take %.1f GB", rows/series, each/1e6, float64(full-empty)/float64(rows), each*1600/1e9)
	if each > 1.3e6 {
		t.Errorf("a series takes %.0f bytes; the size given in docs/conventions.md is wrong now", each)
	}
}
