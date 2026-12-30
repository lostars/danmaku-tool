package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/spf13/cobra"

	"danmaku-tool/cmd/flags"
	"danmaku-tool/internal/api/dandan"
	"danmaku-tool/internal/app"
	"danmaku-tool/internal/config"
	"danmaku-tool/internal/utils"
	"danmaku-tool/internal/web"
)

// timeout in seconds
const (
	defaultServerPort    = 8089
	defaultServerTimeout = 60
	defaultIdleTimeout   = 120
	defaultReadTimeout   = 10
	defaultWriteTimeout  = 60
	defaultCancelTimeout = 5
	webServerC           = "web_server"
)

func serverCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "run as a web server",
	}
	var port int
	cmd.Flags().IntVarP(&port, "port", "p", 0, "server port")

	cmd.RunE = func(_ *cobra.Command, _ []string) error {
		sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		application, err := app.NewServer(sigCtx, flags.ConfigPath)
		if err != nil {
			return err
		}

		cfg := application.Config
		if port <= 0 {
			port = cfg.Server.Port
		}
		if port <= 0 {
			port = defaultServerPort
		}
		timeout := cfg.Server.Timeout
		if timeout <= 0 {
			timeout = defaultServerTimeout
		}

		r := chi.NewRouter()
		r.Use(LoggerMiddleware)
		r.Use(middleware.CleanPath)
		r.Use(middleware.Timeout(time.Duration(timeout) * time.Second))

		r.Get("/", func(w http.ResponseWriter, _ *http.Request) {
			web.ResponseJSON(w, http.StatusOK, map[string]string{"version": config.Version})
		})

		// dandan api
		dandan.RegisterRoute(r, application.Handler)

		writeTimeoutSec := max(defaultWriteTimeout, timeout, cfg.DanDan.Timeout) + 5
		srv := &http.Server{
			Addr:              ":" + strconv.Itoa(port),
			Handler:           middleware.Recoverer(r),
			IdleTimeout:       defaultIdleTimeout * time.Second,
			ReadHeaderTimeout: defaultReadTimeout * time.Second,
			WriteTimeout:      time.Duration(writeTimeoutSec) * time.Second,
		}

		errCh := make(chan error, 1)
		go func() {
			utils.InfoLog(webServerC, "web server started", "port", port)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
			close(errCh)
		}()

		var runErr error
		select {
		case <-sigCtx.Done():
		case srvErr := <-errCh:
			if srvErr != nil {
				utils.ErrorLog(webServerC, "server failed to start", "error", srvErr)
				runErr = srvErr
			}
		}

		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultCancelTimeout*time.Second)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			utils.ErrorLog(webServerC, "server forced to shutdown", "error", err)
		}

		if err := application.Close(); err != nil {
			utils.ErrorLog(webServerC, "application close error", "error", err)
		}

		return runErr
	}

	return cmd
}

func LoggerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var bodyBytes []byte
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Body != nil {
			bodyBytes, _ = io.ReadAll(io.LimitReader(r.Body, web.MaxRequestBodyBytes))
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			r = r.WithContext(web.WithRequestBody(r.Context(), bodyBytes))
		}

		start := time.Now()
		recorder := &web.StatusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)

		utils.InfoLog(webServerC, "request completed",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", recorder.Status),
			slog.Int64("cost_ms", time.Since(start).Milliseconds()),
			slog.String("ip", clientIP(r)),
			"query", r.URL.Query(),
			"body", string(bodyBytes),
		)
	})
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		ip, _, _ := strings.Cut(xff, ",")
		if ip = strings.TrimSpace(ip); ip != "" {
			return ip
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		return xrip
	}
	return r.RemoteAddr
}

func init() {
	rootCmd.AddCommand(serverCmd())
}
