package manage

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ltmesh/internal/version"
)

type httpHandler struct {
	manager      *Manager
	disableWebUI bool
}

func newHTTPHandler(m *Manager) http.Handler {
	return &httpHandler{manager: m, disableWebUI: m != nil && m.disableWebUI}
}

func (h *httpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.Path
	if path == "/api/health" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version.Version})
		return
	}
	if strings.HasPrefix(path, "/api/") {
		if !h.authorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		if isMutating(r.Method) {
			if !h.csrfOK(r) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "CSRF/origin check failed"})
				return
			}
		}
		h.handleAPI(w, r)
		return
	}
	if h.disableWebUI {
		http.NotFound(w, r)
		return
	}
	h.serveStatic(w, r)
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
}

func isMutating(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead:
		return false
	default:
		return true
	}
}

func (h *httpHandler) authorized(r *http.Request) bool {
	token := ""
	if value := r.Header.Get("Authorization"); value != "" {
		const prefix = "bearer "
		if len(value) > len(prefix) && strings.EqualFold(value[:len(prefix)], prefix) {
			token = strings.TrimSpace(value[len(prefix):])
		}
	}
	if token == "" && r.Header.Get("X-LTmesh-Token") != "" {
		token = strings.TrimSpace(r.Header.Get("X-LTmesh-Token"))
	}
	if token == "" || h.manager.token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(h.manager.token)) == 1
}

func (h *httpHandler) csrfOK(r *http.Request) bool {
	if r.Header.Get("X-LTmesh-CSRF") != "1" {
		return false
	}
	if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite != "" && fetchSite != "same-origin" && fetchSite != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Scheme != "http" || parsed.Host != r.Host {
			return false
		}
	}
	return true
}

func (h *httpHandler) confirmed(r *http.Request) bool {
	value := strings.ToLower(strings.TrimSpace(r.Header.Get("X-LTmesh-Confirm")))
	if value == "true" || value == "1" || value == "yes" {
		return true
	}
	query := strings.ToLower(r.URL.Query().Get("confirm"))
	return query == "true" || query == "1" || query == "yes"
}

func (h *httpHandler) handleAPI(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/status":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, http.StatusOK, h.manager.Status())
	case "/api/identity":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, http.StatusOK, h.manager.Status().Identity)
	case "/api/config":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, h.manager.GetConfig())
		case http.MethodPut:
			h.putConfig(w, r)
		default:
			methodNotAllowed(w)
		}
	case "/api/join":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		data, ok := readBody(w, r, 64<<10)
		if !ok {
			return
		}
		var request struct {
			Link string `json:"link"`
		}
		if err := json.Unmarshal(data, &request); err != nil || request.Link == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "link is required"})
			return
		}
		view, err := h.manager.JoinInvite(request.Link)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "config": view})
			return
		}
		writeJSON(w, http.StatusOK, view)
	case "/api/config/validate":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		data, ok := readBody(w, r, 1<<20)
		if !ok {
			return
		}
		data = unwrapConfigBody(data)
		cfg, err := h.manager.ValidateConfig(data)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"valid": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"valid": true, "config": cfg})
	case "/api/config/rollback":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		if !h.confirmed(r) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "explicit confirmation is required"})
			return
		}
		view, err := h.manager.RollbackConfig()
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, view)
	case "/api/core/start":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		h.coreAction(w, "start", h.manager.StartCore)
	case "/api/core/stop":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		if !h.confirmed(r) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "explicit confirmation is required"})
			return
		}
		h.coreAction(w, "stop", h.manager.StopCore)
	case "/api/core/restart":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		if !h.confirmed(r) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "explicit confirmation is required"})
			return
		}
		h.coreAction(w, "restart", h.manager.RestartCore)
	case "/api/logs":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		h.getLogs(w, r)
	case "/api/services":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"services": h.manager.Status().Services})
	case "/api/routes":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"lan_routes": h.manager.Status().LANRoutes})
	case "/api/settings":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, h.manager.GetSettings())
		case http.MethodPut:
			h.putSettings(w, r)
		default:
			methodNotAllowed(w)
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func (h *httpHandler) putConfig(w http.ResponseWriter, r *http.Request) {
	data, ok := readBody(w, r, 1<<20)
	if !ok {
		return
	}
	data = unwrapConfigBody(data)
	view, err := h.manager.SaveConfig(data)
	if err != nil {
		status := http.StatusBadRequest
		if !errors.Is(err, ErrConfigInvalid) {
			status = http.StatusInternalServerError
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *httpHandler) putSettings(w http.ResponseWriter, r *http.Request) {
	data, ok := readBody(w, r, 16<<10)
	if !ok {
		return
	}
	var settings Settings
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid settings: " + err.Error()})
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid settings: trailing JSON value"})
		return
	}
	view, err := h.manager.UpdateSettings(settings)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *httpHandler) coreAction(w http.ResponseWriter, action string, fn func() error) {
	if err := fn(); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrConfigNotFound) {
			status = http.StatusConflict
		} else if errors.Is(err, ErrConfigInvalid) {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, ActionResponse{Action: action, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, ActionResponse{OK: true, Action: action})
}

func (h *httpHandler) getLogs(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	level := strings.ToLower(strings.TrimSpace(query.Get("level")))
	switch level {
	case "", "all", "info", "warn", "error":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "level must be all, info, warn, or error"})
		return
	}
	limit := 200
	if text := query.Get("limit"); text != "" {
		parsed, err := strconv.Atoi(text)
		if err != nil || parsed <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "limit must be a positive integer"})
			return
		}
		limit = parsed
	}
	if limit > 1000 {
		limit = 1000
	}
	entries := h.manager.Logs().Entries(level, limit)
	writeJSON(w, http.StatusOK, LogView{Entries: entries, Limit: limit, Level: level})
}

func (h *httpHandler) serveStatic(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	name := ""
	switch r.URL.Path {
	case "/", "/index.html":
		name = "web/index.html"
	case "/static/app.js":
		name = "web/app.js"
	case "/static/style.css":
		name = "web/style.css"
	case "/static/logo.svg":
		name = "web/logo.svg"
	case "/favicon.ico":
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		http.NotFound(w, r)
		return
	}
	data, err := webAssets.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	switch {
	case strings.HasSuffix(name, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(name, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	}
	_, _ = w.Write(data)
}

func unwrapConfigBody(data []byte) []byte {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return data
	}
	raw, ok := object["config"]
	if !ok || len(object) == 0 {
		return data
	}
	for key := range object {
		if key != "config" && key != "confirm" {
			return data
		}
	}
	return raw
}

func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "request body is too large or unreadable"})
		return nil, false
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "request body is empty"})
		return nil, false
	}
	return data, true
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		methodNotAllowed(w)
		return false
	}
	return true
}

func methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", "GET, POST, PUT")
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(value)
}
