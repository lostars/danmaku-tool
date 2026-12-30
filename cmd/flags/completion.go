package flags

import (
	"strings"

	"github.com/spf13/cobra"

	"danmaku-tool/internal/danmaku"
)

type FProperty[T any] struct {
	Value    T
	Flag     string
	Register FPropertyRegister
	Options  []string
}

type FPropertyRegister interface {
	complete(toComplete string) []string
}

func (f *FProperty[T]) RegisterCompletion(cmd *cobra.Command) {
	if len(f.Options) > 0 {
		_ = cmd.RegisterFlagCompletionFunc(f.Flag, func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
			return f.Options, cobra.ShellCompDirectiveNoFileComp
		})
		return
	}
	if f.Register != nil && f.Flag != "" {
		_ = cmd.RegisterFlagCompletionFunc(f.Flag, func(_ *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return f.Register.complete(toComplete), cobra.ShellCompDirectiveNoFileComp
		})
		return
	}
}

type PlatformCompletion struct{}

func (p *PlatformCompletion) complete(toComplete string) []string {
	var result []string
	for _, v := range danmaku.Platforms() {
		if strings.HasPrefix(v, toComplete) {
			result = append(result, v)
		}
	}
	return result
}
