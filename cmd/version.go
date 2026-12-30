package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"danmaku-tool/internal/config"
)

func versionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "show version info",
	}

	cmd.Run = func(_ *cobra.Command, _ []string) {
		fmt.Println(config.Version)
	}

	return cmd
}

func init() {
	rootCmd.AddCommand(versionCmd())
}
