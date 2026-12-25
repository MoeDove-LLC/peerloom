package main

import (
	"fmt"

	"peerloom/internal/api"
	"peerloom/internal/cli"
)

// patchCommand deletes uploads that lost their record, which happens when the
// disk fails while cross-connect files are being deleted.
func patchCommand() *cli.Command {
	var dry bool
	c := &cli.Command{
		Use: "clean-patch-files", Short: "Delete stored cross-connect files that no record mentions", Args: cli.NoArgs,
		RunE: func(cmd *cli.Command, _ []string) error {
			cfg, d, err := existing(cmd.Context())
			if err != nil {
				return err
			}
			defer d.Close()
			found, err := (&api.API{DB: d, FilesDir: cfg.FilesDir()}).PatchOrphans(cmd.Context(), dry)
			for _, path := range found {
				fmt.Fprintln(cmd.OutOrStdout(), path)
			}
			if err != nil {
				return err
			}
			verb := "Deleted"
			if dry {
				verb = "Would delete"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %d files.\n", verb, len(found))
			return nil
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "only list the files")
	return c
}
