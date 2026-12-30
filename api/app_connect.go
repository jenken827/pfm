package api

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/service"
)

const connectPageTitle = "授权 Homekeeper"

// AppConnectRoute 注册外部应用（homekeeper）自助授权接口与浏览器授权页。
// 这些路由不依赖 PFM 登录 JWT：浏览器授权页自己检查会话 Cookie / OIDC 登录。
func AppConnectRoute(mux *http.ServeMux) {
	mux.HandleFunc("/api/app-connect/request", handleAppConnectRequest)
	mux.HandleFunc("/api/app-connect/status", handleAppConnectStatus)
	mux.HandleFunc("/connect/homekeeper", handleConnectPage)
	mux.HandleFunc("/connect/homekeeper/login", handleConnectLocalLogin)
	mux.HandleFunc("/connect/homekeeper/approve", handleConnectDecision)
	mux.HandleFunc("/connect/homekeeper/deny", handleConnectDecision)
}

func handleAppConnectRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAuthError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		RequestID  string `json:"request_id"`
		PollSecret string `json:"poll_secret"`
		ClientID   string `json:"client_id"`
		Prefix     string `json:"prefix"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if mErr := service.CreateAppConnectRequest(req.ClientID, req.RequestID, req.PollSecret, req.Prefix); mErr != nil {
		writeAuthError(w, http.StatusBadRequest, mErr.E.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func handleAppConnectStatus(w http.ResponseWriter, r *http.Request) {
	var requestID, pollSecret string
	switch r.Method {
	case http.MethodGet:
		requestID = strings.TrimSpace(r.URL.Query().Get("request_id"))
		pollSecret = strings.TrimSpace(r.URL.Query().Get("poll_secret"))
	case http.MethodPost:
		// 应用服务端用 POST JSON 传 poll_secret，避免密钥进入访问日志的 URL。
		body, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
		if err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		var req struct {
			RequestID  string `json:"request_id"`
			PollSecret string `json:"poll_secret"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			writeAuthError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		requestID = strings.TrimSpace(req.RequestID)
		pollSecret = strings.TrimSpace(req.PollSecret)
	default:
		writeAuthError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if requestID == "" || pollSecret == "" {
		writeAuthError(w, http.StatusBadRequest, "request_id and poll_secret are required")
		return
	}
	st := service.GetAppConnectStatus(requestID, pollSecret)
	resp := map[string]any{"status": st.Status}
	switch st.Status {
	case "approved":
		resp["token"] = st.Token
		resp["credential_id"] = st.CredentialID
		resp["prefix"] = st.Prefix
		resp["pfm_user_id"] = st.PfmUserID
		resp["pfm_username"] = st.PfmUsername
	case "denied", "error":
		resp["error"] = st.Error
	}
	writeAuthJSON(w, http.StatusOK, resp)
}

func handleConnectPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		connectHTML(w, http.StatusMethodNotAllowed, "请求方式不支持", "<p>只接受 GET。</p>")
		return
	}
	requestID := strings.TrimSpace(r.URL.Query().Get("request_id"))
	view := service.GetConnectRequestView(requestID)
	if view == nil {
		connectHTML(w, http.StatusNotFound, "授权请求已失效", "<p>该授权请求不存在或已过期，请回到 Homekeeper 重新发起连接。</p>")
		return
	}
	if err := r.ParseForm(); err != nil {
		connectHTML(w, http.StatusBadRequest, "请求无效", "<p>表单解析失败。</p>")
		return
	}
	user, logged := sessionUser(r)
	if !logged {
		if auth.OIDCEnabled() {
			next := r.URL.RequestURI()
			http.Redirect(w, r, "/auth/oidc/browser?next="+url.QueryEscape(next), http.StatusFound)
			return
		}
		if !auth.LocalLoginEnabled() {
			connectHTML(w, http.StatusForbidden, "未登录", "<p>当前未启用 OIDC，且本地密码登录已关闭，无法授权。</p>")
			return
		}
		renderConnectLogin(w, view, "")
		return
	}
	renderConnectConsent(w, view, user.Username)
}

func handleConnectLocalLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		connectHTML(w, http.StatusMethodNotAllowed, "请求方式不支持", "<p>只接受 POST。</p>")
		return
	}
	if !auth.LocalLoginEnabled() {
		connectHTML(w, http.StatusForbidden, "本地登录已关闭", "<p>请通过 Authentik 登录。</p>")
		return
	}
	if err := r.ParseForm(); err != nil {
		connectHTML(w, http.StatusBadRequest, "请求无效", "<p>表单解析失败。</p>")
		return
	}
	requestID := strings.TrimSpace(r.FormValue("request_id"))
	csrf := strings.TrimSpace(r.FormValue("csrf"))
	view := service.GetConnectRequestView(requestID)
	if view == nil || !service.VerifyConnectCSRF(requestID, csrf) {
		connectHTML(w, http.StatusBadRequest, "授权请求已失效", "<p>请回到 Homekeeper 重新发起连接。</p>")
		return
	}
	user, err := auth.GetLocalAuth().Authenticate(r.FormValue("username"), r.FormValue("password"))
	if err != nil {
		renderConnectLogin(w, view, "用户名或密码不对")
		return
	}
	u, err := db.GetUserByID(user)
	if err != nil {
		renderConnectLogin(w, view, "账号不存在")
		return
	}
	token, err := auth.GetLocalAuth().IssueToken(u)
	if err != nil {
		connectHTML(w, http.StatusInternalServerError, "登录失败", "<p>无法签发登录会话，请稍后重试。</p>")
		return
	}
	setSessionCookie(w, r, token)
	http.Redirect(w, r, "/connect/homekeeper?request_id="+url.QueryEscape(requestID), http.StatusFound)
}

func handleConnectDecision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		connectHTML(w, http.StatusMethodNotAllowed, "请求方式不支持", "<p>只接受 POST。</p>")
		return
	}
	if err := r.ParseForm(); err != nil {
		connectHTML(w, http.StatusBadRequest, "请求无效", "<p>表单解析失败。</p>")
		return
	}
	requestID := strings.TrimSpace(r.FormValue("request_id"))
	csrf := strings.TrimSpace(r.FormValue("csrf"))
	user, ok := sessionUser(r)
	if !ok {
		connectHTML(w, http.StatusUnauthorized, "请先登录", "<p>授权需要当前 PFM 用户登录。</p>")
		return
	}
	userID := derefString(user.UserId)
	switch r.URL.Path {
	case "/connect/homekeeper/approve":
		if mErr := service.ApproveConnect(r.Context(), requestID, csrf, userID); mErr != nil {
			connectHTML(w, http.StatusBadRequest, "授权失败", "<p>"+html.EscapeString(mErr.E.Error())+"</p>")
			return
		}
		connectHTML(w, http.StatusOK, "已授权", "<p>Homekeeper 已获得访问下方目录的凭据，可以返回 Homekeeper 查看连接状态。</p>"+
			"<p>如需收回权限，可在 PFM 的“应用凭据”中撤销名为 <code>homekeeper</code> 的凭据。</p>")
	case "/connect/homekeeper/deny":
		if mErr := service.DenyConnect(requestID, csrf); mErr != nil {
			connectHTML(w, http.StatusBadRequest, "操作失败", "<p>"+html.EscapeString(mErr.E.Error())+"</p>")
			return
		}
		connectHTML(w, http.StatusOK, "已拒绝", "<p>已拒绝 Homekeeper 的连接请求，可以关闭此页面。</p>")
	default:
		connectHTML(w, http.StatusNotFound, "页面不存在", "")
	}
}

func renderConnectLogin(w http.ResponseWriter, view *service.ConnectRequestView, errMsg string) {
	var b strings.Builder
	if errMsg != "" {
		b.WriteString(`<p class="err">` + html.EscapeString(errMsg) + `</p>`)
	}
	b.WriteString(`<form method="post" action="/connect/homekeeper/login">`)
	b.WriteString(`<input type="hidden" name="request_id" value="` + html.EscapeString(view.RequestID) + `">`)
	b.WriteString(`<input type="hidden" name="csrf" value="` + html.EscapeString(view.CSRF) + `">`)
	b.WriteString(`<label>PFM 用户名<input name="username" autocomplete="username" required></label>`)
	b.WriteString(`<label>密码<input name="password" type="password" autocomplete="current-password" required></label>`)
	b.WriteString(`<button type="submit">登录并继续</button></form>`)
	connectHTML(w, http.StatusOK, connectPageTitle, b.String())
}

func renderConnectConsent(w http.ResponseWriter, view *service.ConnectRequestView, username *string) {
	prefix := view.Prefix
	if prefix == "" {
		prefix = "（你的 PFM 根目录）"
	}
	name := ""
	if username != nil {
		name = *username
	}
	body := `<p>当前 PFM 账号：<b>` + html.EscapeString(name) + `</b></p>` +
		`<p>应用 <b>Homekeeper</b> 请求在你的 PFM 中访问以下目录：</p>` +
		`<pre class="prefix">` + html.EscapeString(prefix) + `</pre>` +
		`<p>授权后 Homekeeper 可以读取、上传、删除该目录及其子目录中的文件（仅此目录）。</p>` +
		`<form method="post" action="/connect/homekeeper/approve">` +
		`<input type="hidden" name="request_id" value="` + html.EscapeString(view.RequestID) + `">` +
		`<input type="hidden" name="csrf" value="` + html.EscapeString(view.CSRF) + `">` +
		`<button class="primary" type="submit">同意授权</button></form>` +
		`<form method="post" action="/connect/homekeeper/deny">` +
		`<input type="hidden" name="request_id" value="` + html.EscapeString(view.RequestID) + `">` +
		`<input type="hidden" name="csrf" value="` + html.EscapeString(view.CSRF) + `">` +
		`<button type="submit">拒绝</button></form>`
	connectHTML(w, http.StatusOK, connectPageTitle, body)
}

func connectHTML(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` +
		html.EscapeString(title) + `</title><style>body{font-family:system-ui,sans-serif;max-width:560px;margin:48px auto;padding:0 20px;color:#222}` +
		`h1{font-size:22px}label{display:block;margin:12px 0}input{display:block;width:100%;padding:8px;margin-top:4px;box-sizing:border-box}` +
		`button{padding:10px 18px;margin-top:12px;cursor:pointer}button.primary{background:#1565c0;color:#fff;border:0}` +
		`.prefix{background:#f3f4f6;padding:12px;border-radius:6px}.err{color:#c62828}</style></head><body><h1>` +
		html.EscapeString(title) + `</h1>` + body + `</body></html>`))
}

// derefString is defined in api/oidc.go; keep this file self-contained enough for its own helpers.
var _ = io.EOF
