package dandan

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"danmaku-tool/internal/web"
)

func RegisterRoute(route *chi.Mux, h *Handler) {
	timeout := h.cfg.DanDan.Timeout
	if timeout <= 0 {
		timeout = 60
	}
	dandanRoute := route.Group(func(d chi.Router) {
		dandanOptions := cors.New(cors.Options{
			AllowedOrigins: []string{"*"},
			AllowedMethods: []string{http.MethodGet, http.MethodPost},
			AllowedHeaders: []string{"*"},
		})
		d.Use(dandanOptions.Handler)
		d.Use(middleware.Timeout(time.Duration(timeout) * time.Second))
		d.Use(middleware.SetHeader("Content-Type", "application/json"))
		d.Use(middleware.SetHeader("Cache-Control", "no-cache"))
		d.Use(middleware.Compress(5, "application/json"))
		d.Use(h.TokenValidatorMiddleware)
		d.Use(h.cache.Middleware)
		d.Use(h.SourceModeConfigurer)
	})
	dandanRoute.Route("/api/v1/{token}/api/v2", h.apiRoute())
	dandanRoute.Route("/api/v1/{token}", h.apiRoute())
}

func (h *Handler) apiRoute() func(r chi.Router) {
	return func(r chi.Router) {
		r.Get("/comment/{id}", h.CommentHandler)
		r.Post("/match", h.MatchHandler)
		r.Get("/search/anime", h.SearchAnime)
		r.Get("/bangumi/{id}", h.AnimeInfo)
	}
}

func (h *Handler) SourceModeConfigurer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.source == nil {
			web.ResponseJSON(w, http.StatusNotFound, map[string]string{
				"message": "no available source",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) TokenValidatorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.cfg.DanDan.DisableAuth {
			next.ServeHTTP(w, r)
			return
		}
		token := chi.URLParam(r, "token")
		if h.cfg.ValidToken(token) {
			next.ServeHTTP(w, r)
			return
		}
		web.ResponseJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
	})
}
