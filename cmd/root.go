package cmd

import (
	"os"

	"github.com/spf13/cobra"

	"danmaku-tool/cmd/flags"
	_ "danmaku-tool/internal/metadata"
	_ "danmaku-tool/internal/platform"
)

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

var rootCmd = &cobra.Command{
	Use:   "danmaku",
	Short: "danmaku-tool is a danmaku scraper tool",
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&flags.ConfigPath, "config", "c", "", "config path")
}
