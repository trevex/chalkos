package chalkbuild

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/chalkos-dev/chalkos/pkg/cli"
	"github.com/chalkos-dev/chalkos/pkg/ociimage"
)

func ociCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "oci <image dir> <layout dir>",
		Short:   "Write an image directory as an OCI image layout",
		Long:    ociLong,
		Example: ociExample,
		Args:    cli.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return writeOCI(cmd.Context(), cmd.OutOrStdout(), args)
		},
	}
}

// writeOCI writes the OCI image layout of the image directory args name and prints its
// manifest's digest.
func writeOCI(ctx context.Context, stdout io.Writer, args []string) error {
	if err := os.MkdirAll(filepath.Dir(args[1]), 0o755); err != nil {
		return err
	}
	img, closeImage, err := ociimage.FromDirectory(ctx, args[0])
	if err != nil {
		return err
	}
	defer closeImage()
	digest, err := ociimage.WriteLayout(ctx, img, args[1])
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "wrote %s, manifest %s\n", args[1], digest)
	return nil
}

func pushCommand() *cobra.Command {
	var reg Registry
	cmd := &cobra.Command{
		Use:     "push <layout dir> <reference>",
		Short:   "Push an OCI image layout to a registry",
		Long:    pushLong,
		Example: pushExample,
		Args:    cli.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return push(cmd.Context(), cmd.OutOrStdout(), reg, args[0], args[1])
		},
	}
	reg.AddFlags(cmd.Flags())
	return cmd
}

// push pushes the image of the layout dir to ref and prints the pushed manifest's reference by
// digest.
func push(ctx context.Context, stdout io.Writer, reg Registry, dir, ref string) error {
	img, err := ociimage.ReadLayout(dir)
	if err != nil {
		return err
	}
	pinned, err := reg.Push(ctx, img, ref)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, pinned)
	return nil
}

func pullCommand() *cobra.Command {
	var reg Registry
	var layout bool
	cmd := &cobra.Command{
		Use:     "pull <reference> <dir>",
		Short:   "Pull an image from a registry into an image directory or an OCI image layout",
		Long:    pullLong,
		Example: pullExample,
		Args:    cli.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return pull(cmd.Context(), cmd.OutOrStdout(), reg, args[0], args[1], layout)
		},
	}
	cmd.Flags().BoolVar(&layout, "layout", false, "write the OCI layout the registry serves, whose manifest keeps its digest, instead of an image directory")
	reg.AddFlags(cmd.Flags())
	return cmd
}

// pull pulls the image ref names into dir and prints the reference by digest it resolved.
func pull(ctx context.Context, stdout io.Writer, reg Registry, ref, dir string, layout bool) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	p, err := reg.Pull(ctx, ref, dir, layout)
	if err != nil {
		return err
	}
	switch {
	case p.Present:
		fmt.Fprintf(stdout, "%s holds %s already; nothing pulled\n", dir, p.Reference)
	case p.Reference == ref:
		fmt.Fprintf(stdout, "pulled %s into %s\n", ref, dir)
	default:
		fmt.Fprintf(stdout, "pulled %s as %s into %s\n", ref, p.Reference, dir)
	}
	return nil
}
