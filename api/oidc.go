package api

import (
	"encoding/json"
	"html"
	"net/http"
	"strings"
	"sync"

	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/config"
	"github.com/jenken827/pfm/internal/oidcflow"
	"github.com/jenken827/pfm/internal/service"
)

var (
	oidcFlowOnce sync.Once
	oidcFlowInst *oidcflow.Flow
)

func getOIDCFlow() *oidcflow.Flow {
	oidcFlowOnce.Do(func() {
		cfg := config.GetConfig().Auth.OIDC
		if !cfg.Enabled {
			return
		}
		oidcFlowInst = oidcflow.New(oidcflow.Config{
			Issuer:       cfg.Issuer,
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			RedirectURL:  cfg.RedirectURL,
			Scopes:       cfg.Scopes,
		})
	})
	return oidcFlowInst
}

// OIDCRoute 注册 OIDC 登录、回调、轮询与认证配置 discovered 端点（均为裸 HTTP）。
func OIDCRoute(mux *http.ServeMux) {
	mux.HandleFunc("/api/auth/config", handleAuthConfig)
	mux.HandleFunc("/api/auth/oidc/start", handleOIDCStart)
	mux.HandleFunc("/api/auth/oidc/poll", handleOIDCPoll)
	mux.HandleFunc("/auth/oidc/callback", handleOIDCCallback)
	mux.HandleFunc("/auth/oidc/browser", handleOIDCBrowserStart)
}

func writeAuthJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAuthError(w http.ResponseWriter, status int, message string) {
	writeAuthJSON(w, status, map[string]string{"error": message})
}

func handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"oidc_enabled":        auth.OIDCEnabled(),
		"local_login_enabled": auth.LocalLoginEnabled(),
	})
}

func handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeAuthError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flow := getOIDCFlow()
	if flow == nil {
		writeAuthError(w, http.StatusNotFound, "OIDC login is not enabled")
		return
	}
	loginID, authURL, err := flow.Start(r.Context(), "")
	if err != nil {
		writeAuthError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]string{
		"login_id": loginID,
		"auth_url": authURL,
	})
}

func handleOIDCPoll(w http.ResponseWriter, r *http.Request) {
	flow := getOIDCFlow()
	if flow == nil {
		writeAuthError(w, http.StatusNotFound, "OIDC login is not enabled")
		return
	}
	loginID := strings.TrimSpace(r.URL.Query().Get("login_id"))
	if loginID == "" {
		writeAuthError(w, http.StatusBadRequest, "login_id is required")
		return
	}
	res := flow.Poll(loginID)
	if res.Status != oidcflow.StatusOK {
		payload := map[string]any{"status": res.Status}
		if res.Error != "" {
			payload["error"] = res.Error
		}
		writeAuthJSON(w, http.StatusOK, payload)
		return
	}
	u, err := dbGetUser(res.UserID)
	if err != nil {
		writeAuthJSON(w, http.StatusOK, map[string]any{"status": oidcflow.StatusError, "error": "local user not found"})
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"status":   oidcflow.StatusOK,
		"token":    res.Token,
		"user_id":  u.UserId,
		"name":     u.Username,
		"email":    u.Email,
		"is_admin": dbIsAdmin(res.UserID),
		"avatar":   u.Avatar,
	})
}

// dbGetUser / dbIsAdmin 薄封装让 handler 不直接依赖 db 包的类型细节。
func dbGetUser(userID string) (*userRow, error) {
	u, err := dbGetUserImpl(userID)
	if err != nil {
		return nil, err
	}
	return &userRow{UserId: u.UserId, Username: u.Username, Email: u.Email, Avatar: u.Avatar}, nil
}

func dbIsAdmin(userID string) bool { return dbIsAdminImpl(userID) }

func handleOIDCBrowserStart(w http.ResponseWriter, r *http.Request) {
	flow := getOIDCFlow()
	if flow == nil {
		http.Error(w, "OIDC login is not enabled", http.StatusNotFound)
		return
	}
	next := r.URL.Query().Get("next")
	_, authURL, err := flow.Start(r.Context(), next)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	flow := getOIDCFlow()
	if flow == nil {
		renderOIDCHTML(w, http.StatusNotFound, "OIDC login is not enabled", false)
		return
	}
	if r.Method != http.MethodGet {
		renderOIDCHTML(w, http.StatusMethodNotAllowed, "callback only accepts GET", false)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		desc := r.URL.Query().Get("error_description")
		if desc != "" {
			e += ": " + desc
		}
		if state := strings.TrimSpace(r.URL.Query().Get("state")); state != "" {
			flow.FailState(state, "OIDC login failed: "+e)
		}
		renderOIDCHTML(w, http.StatusBadRequest, "OIDC login failed", false)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		renderOIDCHTML(w, http.StatusBadRequest, "callback parameters are incomplete", false)
		return
	}
	claims, loginID, next, err := flow.Callback(r.Context(), code, state)
	if err != nil {
		renderOIDCHTML(w, http.StatusUnauthorized, err.Error(), false)
		return
	}
	token, user, mErr := service.OIDCLogin(r.Context(), claims)
	if mErr != nil {
		flow.Fail(loginID, mErr.E.Error())
		renderOIDCHTML(w, http.StatusForbidden, mErr.E.Error(), false)
		return
	}
	if next != "" {
		setSessionCookie(w, r, token)
		flow.Cancel(loginID)
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	flow.Complete(loginID, token, 0, derefString(user.UserId), derefString(user.Username))
	renderOIDCHTML(w, http.StatusOK, "Login succeeded. Return to the app; if the app is already open, you can close this page.", true)
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func renderOIDCHTML(w http.ResponseWriter, status int, message string, ok bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	title, color := "Login failed", "#c62828"
	if ok {
		title, color = "Login succeeded", "#2e7d32"
	}
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` +
		html.EscapeString(title) + `</title></head><body style="font-family:system-ui,sans-serif;padding:32px;text-align:center">` +
		`<h2 style="color:` + color + `">` + html.EscapeString(title) + `</h2><p>` + html.EscapeString(message) + `</p></body></html>`))
}
