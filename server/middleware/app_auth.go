package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jenken827/pfm/globals"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/models"
)

// AppAuthMiddleware 应用接入凭据（/api/app/**）的鉴权。
//
// 与 restAuthMiddleware 一致的两件事：把 Claims 与 UserSpace 注入 ctx，让 service 层的
// 归属校验与落盘 provider 解析照常工作。区别只有三点：
//   - 只认 `Authorization: Bearer pfm_app_…`，不认 JWT / MCP 令牌（前缀不符直接拒，
//     反过来 JWT 也进不了这里——两条链路互不冒用）；
//   - `IsAdmin` 恒为 false：哪怕凭据归属用户是管理员，app 请求也不带管理员身份；
//   - `UserContext.RootFileID` 被覆盖成**凭据的命名空间根**（服务层解析默认根时用）。
//
// 注意：RootFileID 只是"默认根"，不是授权边界——真正的越界拦截在
// service.AuthorizeAppFile（见该函数注释）。
func AppAuthMiddleware(w http.ResponseWriter, r *http.Request) (*auth.Claims, error) {
	rawToken := bearerTokenOf(r)
	if rawToken == "" {
		return nil, errors.New("缺少 Authorization: Bearer <应用凭据>")
	}
	if !strings.HasPrefix(rawToken, auth.AppTokenPrefix) {
		return nil, errors.New("不是应用凭据（需要 pfm_app_ 前缀）")
	}

	principal, err := auth.VerifyAppToken(rawToken)
	if err != nil {
		// 失败原因照实回给调用方（无效 / 已禁用 / 已过期 / 根目录失效），但不回显令牌
		return nil, err
	}

	claims := &auth.Claims{
		User: auth.User{Id: principal.UserID, Name: "app:" + principal.ClientID},
	}
	//nolint:staticcheck // ctx key 与 restAuthMiddleware / mcp 入口保持同一口径（globals.ContextUserKey）
	ctx := context.WithValue(r.Context(), globals.ContextUserKey, claims)
	ctx = injectUserSpace(ctx, claims.User.Id)
	overrideAppUserSpace(ctx, principal)
	ctx = auth.WithAppPrincipal(ctx, principal)
	*r = *r.WithContext(ctx)

	return claims, nil
}

// overrideAppUserSpace 把注入的用户空间收敛到凭据命名空间。
//
// UserSpace 本身由用户分配集决定（App 不能放大可用 provider 范围），这里只改
// RootFileID（默认根）并强制 IsAdmin=false。
func overrideAppUserSpace(ctx context.Context, principal *auth.AppPrincipal) {
	space, ok := ctx.Value(globals.ContextUserSpaceKey).(*models.UserContext)
	if !ok || space == nil {
		return
	}
	space.RootFileID = principal.RootFolderID
	space.IsAdmin = false
}

// bearerTokenOf 取 Authorization: Bearer <token> 里的令牌
func bearerTokenOf(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return ""
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}
