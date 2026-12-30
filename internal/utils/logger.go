package utils

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	globalLogger atomic.Pointer[slog.Logger]
	debugEnabled atomic.Bool
)

func init() {
	globalLogger.Store(slog.Default())
}

func getLogger() *slog.Logger {
	if l := globalLogger.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// DebugEnabled reports whether debug logging is currently enabled.
func DebugEnabled() bool {
	return debugEnabled.Load()
}

func prependComponent(component string, args []any) []any {
	allArgs := make([]any, 0, len(args)+2)
	allArgs = append(allArgs, "component", component)
	allArgs = append(allArgs, args...)
	return allArgs
}

func InfoLog(component, msg string, args ...any) {
	getLogger().Info(msg, prependComponent(component, args)...)
}

func DebugLog(component, msg string, args ...any) {
	if !debugEnabled.Load() {
		return
	}
	getLogger().Debug(msg, prependComponent(component, args)...)
}

func ErrorLog(component, msg string, args ...any) {
	getLogger().Error(msg, prependComponent(component, args)...)
}

func WarnLog(component, msg string, args ...any) {
	getLogger().Warn(msg, prependComponent(component, args)...)
}

// InitLogger 允许重复初始化以适应不同场景日志输出
func InitLogger(debug, jsonFormat bool) {
	debugEnabled.Store(debug)
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	options := &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.TimeKey {
				formattedTime := attr.Value.Time().Format("2006-01-02 15:04:05")
				return slog.String(slog.TimeKey, formattedTime)
			}
			return attr
		},
	}

	if jsonFormat {
		globalLogger.Store(slog.New(slog.NewJSONHandler(os.Stdout, options)))
	} else {
		globalLogger.Store(slog.New(&customTextHandler{
			mu:   &sync.Mutex{},
			w:    os.Stdout,
			opts: options,
		}))
	}
}

type customTextHandler struct {
	mu     *sync.Mutex
	w      io.Writer
	opts   *slog.HandlerOptions
	attrs  []slog.Attr
	groups []string
}

func (h *customTextHandler) Handle(_ context.Context, r slog.Record) error {
	var sb strings.Builder
	sb.Grow(128)
	sb.WriteString(r.Time.Format("2006-01-02 15:04:05"))
	sb.WriteByte(' ')
	lvl := r.Level.String()
	sb.WriteString(lvl)
	for i := len(lvl); i < 5; i++ {
		sb.WriteByte(' ')
	}
	sb.WriteByte(' ')
	sb.WriteString(r.Message)

	prefix := ""
	if len(h.groups) > 0 {
		prefix = strings.Join(h.groups, ".") + "."
	}
	writeAttr := func(a slog.Attr) bool {
		if a.Key == slog.TimeKey || a.Key == slog.LevelKey || a.Equal(slog.Attr{}) {
			return true
		}
		sb.WriteByte(' ')
		sb.WriteString(prefix)
		sb.WriteString(a.Key)
		sb.WriteByte('=')
		_, _ = fmt.Fprint(&sb, a.Value.Resolve())
		return true
	}
	for _, a := range h.attrs {
		writeAttr(a)
	}
	r.Attrs(writeAttr)
	sb.WriteByte('\n')

	h.mu.Lock()
	_, err := io.WriteString(h.w, sb.String())
	h.mu.Unlock()
	return err
}

func (h *customTextHandler) Enabled(_ context.Context, level slog.Level) bool {
	minLevel := slog.LevelInfo
	if h.opts != nil && h.opts.Level != nil {
		minLevel = h.opts.Level.Level()
	}
	return level >= minLevel
}

func (h *customTextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	cloned := *h
	cloned.attrs = append(slices.Clone(h.attrs), attrs...)
	return &cloned
}

func (h *customTextHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cloned := *h
	cloned.groups = append(slices.Clone(h.groups), name)
	return &cloned
}
