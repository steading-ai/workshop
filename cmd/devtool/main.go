// Command devtool runs Workshop's development tasks, as `go tool devtool
// <command>`: generate, check-generated, test, version and release-local.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/steading-ai/workshop"
	"github.com/steading-ai/workshop/internal/devtool"
	"github.com/steading-ai/workshop/version"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := root().ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "devtool:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "devtool",
		Short:         "Workshop's development tasks",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.CompletionOptions.DisableDefaultCmd = true
	cmd.AddCommand(generateCmd(), checkGeneratedCmd(), testCmd(), versionCmd(), releaseCmd())
	return cmd
}

// repo finds the repository root from the working directory, and its
// configuration when load is set.
func repo(cmd *cobra.Command, load bool) (string, devtool.Config, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", devtool.Config{}, err
	}
	root, err := devtool.RepoRoot(cmd.Context(), wd)
	if err != nil || !load {
		return root, devtool.Config{}, err
	}
	c, err := devtool.LoadConfig(root)
	return root, c, err
}

func generateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "generate",
		Short: "Run the generators devtool.toml lists, in order",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, c, err := repo(cmd, true)
			if err != nil {
				return err
			}
			return devtool.Generate(cmd.Context(), root, c, cmd.OutOrStdout())
		},
	}
}

func checkGeneratedCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check-generated",
		Short: "Fail if generate would change any file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, c, err := repo(cmd, true)
			if err != nil {
				return err
			}
			return devtool.CheckGenerated(cmd.Context(), root, c, cmd.ErrOrStderr())
		},
	}
}

func testCmd() *cobra.Command {
	var label string
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Run the specs carrying a label (unit specs can't reach a container runtime)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, _, err := repo(cmd, false)
			if err != nil {
				return err
			}
			return devtool.Test(cmd.Context(), root, label, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "the spec label: unit or integration")
	_ = cmd.MarkFlagRequired("label")
	return cmd
}

func versionCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print Workshop's version with build metadata",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			v := version.WithBuildInfo(workshop.Version())
			if !asJSON {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), v)
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				Version string `json:"version"`
				Major   int    `json:"major"`
				Minor   int    `json:"minor"`
				Patch   int    `json:"patch"`
				Build   string `json:"build,omitempty"`
				Go      string `json:"go"`
			}{v.String(), v.Major, v.Minor, v.Patch, v.Build, runtime.Version()})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print a JSON object")
	return cmd
}

func releaseCmd() *cobra.Command {
	var patch bool
	cmd := &cobra.Command{
		Use:   "release-local",
		Short: "Tag the next version on a clean main and publish it to the file proxy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, _, err := repo(cmd, false)
			if err != nil {
				return err
			}
			dir, err := devtool.ProxyDir()
			if err != nil {
				return err
			}
			v, err := devtool.Release(cmd.Context(), root, devtool.ReleaseOptions{Patch: patch, ProxyDir: dir})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "released %s to %s\n", v, dir)
			return err
		},
	}
	cmd.Flags().BoolVar(&patch, "patch", false, "release the next patch instead of the next minor version")
	return cmd
}
