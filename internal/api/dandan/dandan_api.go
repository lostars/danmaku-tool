package dandan

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/service"
	"danmaku-tool/internal/web"
)

type Handler struct {
	cfg    *config.DanmakuConfig
	source service.DandanSourceMode
	cache  *DanmakuCache
}

func NewHandler(cfg *config.DanmakuConfig, source service.DandanSourceMode, cache *DanmakuCache) *Handler {
	return &Handler{
		cfg:    cfg,
		source: source,
		cache:  cache,
	}
}

func (h *Handler) CommentHandler(w http.ResponseWriter, r *http.Request) {
	var param service.CommentParam
	if err := web.Decoder.Decode(&param, r.URL.Query()); err != nil {
		web.ResponseJSON(w, http.StatusBadRequest, map[string]string{})
		return
	}
	commentID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		web.ResponseJSON(w, http.StatusBadRequest, map[string]string{})
		return
	}
	param.ID = commentID

	comment, err := h.source.GetDanmaku(r.Context(), param)
	if err != nil {
		web.ErrResponseJSON(w, err)
		return
	}
	code := http.StatusOK
	if len(comment.Comments) < 1 {
		code = http.StatusNotFound
	}

	web.ResponseJSON(w, code, comment)
}

func (h *Handler) MatchHandler(w http.ResponseWriter, r *http.Request) {
	var param service.MatchParam
	if err := web.DecodeJSONBody(r, &param); err != nil {
		web.ResponseJSON(w, http.StatusBadRequest, map[string]string{})
		return
	}

	result, err := h.source.Match(r.Context(), param)
	if err != nil {
		web.ErrResponseJSON(w, err)
		return
	}
	code := http.StatusOK
	if len(result.Matches) < 1 {
		code = http.StatusNotFound
	}

	web.ResponseJSON(w, code, result)
}

func (h *Handler) SearchAnime(w http.ResponseWriter, r *http.Request) {
	keyword := r.URL.Query().Get("keyword")

	result := h.source.SearchAnime(r.Context(), keyword)
	code := http.StatusOK
	if len(result.Anime) < 1 {
		code = http.StatusNotFound
	}
	web.ResponseJSON(w, code, result)
}

func (h *Handler) AnimeInfo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	result, err := h.source.AnimeInfo(r.Context(), id)
	if err != nil {
		web.ErrResponseJSON(w, err)
		return
	}
	code := http.StatusOK
	if result.Bangumi == nil {
		code = http.StatusNotFound
	}
	web.ResponseJSON(w, code, result)
}
