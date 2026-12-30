package cmd

import (
	"context"
	"errors"
	"fmt"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"danmaku-tool/cmd/flags"
	"danmaku-tool/internal/app"
	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

const scrapeCmdC = "scrape_cmd"

func scraperCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "scrape <id>",
		Short: "scrape danmaku from id",
		Args:  cobra.ExactArgs(1),
	}

	platform := flags.FProperty[string]{
		Flag:     "platform",
		Register: &flags.PlatformCompletion{},
		Options:  danmaku.Platforms(),
	}
	cmd.Flags().StringVar(&platform.Value, platform.Flag, "", "danmaku platform: \n"+strings.Join(platform.Options, "\n"))
	platform.RegisterCompletion(cmd)

	var parse bool
	cmd.Flags().BoolVar(&parse, "parse", false, "parse media id string to number")

	cmd.RunE = func(_ *cobra.Command, args []string) error {
		sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		application, err := app.NewCLI(sigCtx, flags.ConfigPath)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := application.Close(); closeErr != nil {
				utils.ErrorLog(scrapeCmdC, closeErr.Error())
			}
		}()

		id := args[0]
		if id == "" {
			utils.ErrorLog(scrapeCmdC, "id is empty")
			return errors.New("id is empty")
		}

		scraper := application.Manager.GetScraper(platform.Value)
		if scraper == nil {
			if !danmaku.ValidPlatform(platform.Value) {
				utils.ErrorLog(scrapeCmdC, "unsupported platform", "platform", platform.Value)
			}
			return nil
		}
		if parse {
			if parser, ok := scraper.(danmaku.MediaIDParser); ok {
				fmt.Printf("%s -> %d\n", id, parser.ParseNumber(id))
			} else {
				utils.ErrorLog(scrapeCmdC, "platform not support parse", "platform", scraper.Platform())
			}
			return nil
		}

		start := time.Now()
		if err := scraper.Scrape(sigCtx, id); err != nil {
			utils.ErrorLog(scrapeCmdC, err.Error())
			return err
		}
		utils.InfoLog(scrapeCmdC, "scrape cmd done", "cost_ms", time.Since(start).Milliseconds())
		return nil
	}

	return cmd
}

func init() {
	rootCmd.AddCommand(scraperCmd())
}
