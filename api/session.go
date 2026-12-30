package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
)

const sessionCookieName = "pfm_session"

// setSessionCookie 写入内置 Web / 连接授权页使用的 HttpOnly 会话 Cookie。
func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		MaxAge:   int((30 * 24 * time.Hour).Seconds()),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		MaxAge:   -1,
	})
}

// sessionFromRequest 读取 Cookie 里的 PFM 本地 JWT。
func sessionFromRequest(r *http.Request) (*auth.Claims, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	claims, err := auth.GetLocalAuth().VerifyToken(c.Value)
	if err != nil {
		return nil, false
	}
	return claims, true
}

func sessionUser(r *http.Request) (*entity.UserORM, bool) {
	claims, ok := sessionFromRequest(r)
	if !ok || claims.User.Id == "" {
		return nil, false
	}
	u, err := db.GetUserByID(claims.User.Id)
	if err != nil {
		return nil, false
	}
	return u, true
}
