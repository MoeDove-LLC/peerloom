package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"peerloom/internal/cli"
	"peerloom/internal/logo"
	"peerloom/internal/settings"
)

func logosCommand() *cli.Command {
	root := &cli.Command{Use: "logos", Short: "Look at the logos of members"}
	percent := 0
	check := &cli.Command{
		Use: "check [DIR]", Short: "List logos whose edge is not transparent enough", Args: cli.MaximumNArgs(1),
		Long: `List logos whose edge is not transparent enough. On a coloured page they show
as a box.

Members cannot upload such a logo while the settings ask for transparency, but
operators can, and imported ones were never looked at. DIR checks the PNG files
in a directory and below it instead, for example before they are uploaded.`,
		Example: `  sudo peerloom-run logos check
  sudo peerloom-run logos check --percent 50 /srv/new-logos`,
		RunE: func(cmd *cli.Command, args []string) error {
			c := logoCheck{out: cmd.OutOrStdout(), percent: percent}
			var err error
			if len(args) == 1 {
				if c.percent == 0 {
					c.percent = 20
				}
				err = c.directory(args[0])
			} else {
				err = c.members(cmd.Context())
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(c.out, "%d of %d logos have less than %d%% transparent edge.\n", c.bad, c.all, c.percent)
			return nil
		},
	}
	check.Flags().IntVar(&percent, "percent", 0, "how much of the outermost line of pixels has to be transparent (default: as in the settings, or 20 for DIR)")
	root.AddCommand(check)
	return root
}

type logoCheck struct {
	out      io.Writer
	percent  int
	bad, all int
}

// look prints a logo that fails. One that cannot be read is named and does not
// end the list.
func (c *logoCheck) look(name, path string) {
	c.all++
	data, err := os.ReadFile(path)
	var pic logo.Picture
	if err == nil {
		pic, err = logo.Look(data)
	}
	switch {
	case errors.Is(err, logo.ErrPNG), errors.Is(err, logo.ErrSize):
		fmt.Fprintf(c.out, "%s: not a PNG file of at most %d x %d pixels\n", name, logo.MaxSide, logo.MaxSide)
	case err != nil:
		fmt.Fprintf(c.out, "%s: %v\n", name, err)
	case pic.Edge < float64(c.percent)/100:
		c.bad++
		fmt.Fprintf(c.out, "%s: %d%%\n", name, int(pic.Edge*100))
	}
}

func (c *logoCheck) directory(dir string) error {
	return filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() && strings.EqualFold(filepath.Ext(path), ".png") {
			c.look(path, path)
		}
		return err
	})
}

func (c *logoCheck) members(ctx context.Context) error {
	cfg, d, err := existing(ctx)
	if err != nil {
		return err
	}
	defer d.Close()
	if c.percent == 0 {
		var set struct{ LogosTransparentPercent int }
		if err := settings.Read(ctx, d, "members", &set); err != nil {
			return err
		}
		c.percent = set.LogosTransparentPercent
	}
	rs, err := d.QueryContext(ctx, `SELECT m.name, l.storage_key FROM member_logos l JOIN members m ON m.id = l.member_id ORDER BY m.name COLLATE NOCASE`)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var name, file string
		if err := rs.Scan(&name, &file); err != nil {
			return err
		}
		c.look(name, filepath.Join(cfg.FilesDir(), "logos", file))
	}
	return rs.Err()
}
