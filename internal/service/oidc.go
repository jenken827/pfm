package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/config"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/internal/oidcflow"
	"github.com/jenken827/pfm/pkg/llog"
	"gorm.io/gorm"
)

func oidcBool(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func oidcAllowed(claims *oidcflow.Claims) bool {
	cfg := config.GetConfig()
	if cfg == nil || len(cfg.Auth.OIDC.AllowedGroups) == 0 {
		return true
	}
	allow := make(map[string]bool, len(cfg.Auth.OIDC.AllowedGroups))
	for _, g := range cfg.Auth.OIDC.AllowedGroups {
		allow[strings.TrimSpace(g)] = true
	}
	for _, g := range claims.Groups {
		if allow[g] {
			return true
		}
	}
	return false
}

func oidcInAdminGroup(claims *oidcflow.Claims) bool {
	cfg := config.GetConfig()
	if cfg == nil || len(cfg.Auth.OIDC.AdminGroups) == 0 {
		return false
	}
	allow := make(map[string]bool, len(cfg.Auth.OIDC.AdminGroups))
	for _, g := range cfg.Auth.OIDC.AdminGroups {
		allow[strings.TrimSpace(g)] = true
	}
	for _, g := range claims.Groups {
		if allow[g] {
			return true
		}
	}
	return false
}

func oidcUsername(claims *oidcflow.Claims) string {
	u := strings.TrimSpace(claims.Username)
	if u == "" {
		var b strings.Builder
		for _, r := range claims.Subject {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			}
		}
		u = "oidc_" + b.String()
		if u == "oidc_" {
			u = "oidc_user"
		}
	}
	if len(u) > 64 {
		u = u[:64]
	}
	return u
}

// OIDCResolveUser 按 OIDC 身份找到 PFM 用户；首次登录可按配置关联同名本地用户或创建用户。
func OIDCResolveUser(ctx context.Context, claims *oidcflow.Claims) (*entity.UserORM, *models.Err) {
	if claims == nil || claims.Subject == "" {
		return nil, &models.Err{E: errors.New("OIDC 身份信息缺失"), C: native.RespCode_PARAMS_ERROR}
	}
	if !oidcAllowed(claims) {
		return nil, &models.Err{E: errors.New("当前 Authentik 账号不在允许登录的组内"), C: native.RespCode_PERMISSION_DENIED}
	}

	if ident, err := db.GetOIDCIdentity(claims.Issuer, claims.Subject); err == nil {
		u, gerr := db.GetUserByID(ident.UserId)
		if gerr != nil {
			return nil, &models.Err{E: errors.New("OIDC 绑定的本地用户不存在"), C: native.RespCode_NOT_FOUND}
		}
		oidcApplyAdmin(u, claims)
		return u, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &models.Err{E: fmt.Errorf("查询 OIDC 绑定失败: %w", err), C: native.RespCode_DB_ERROR}
	}

	cfg := config.GetConfig()
	username := oidcUsername(claims)
	u, err := db.GetUserByUsername(username)
	created := false
	if err == nil {
		userID := derefStr(u.UserId)
		if existing, ierr := db.GetOIDCIdentityByUser(userID, claims.Issuer); ierr == nil {
			return nil, &models.Err{
				E: fmt.Errorf("本地用户 %s 已绑定其他 Authentik 账号（%s），请联系管理员处理", username, existing.Subject),
				C: native.RespCode_ALREADY_EXISTS,
			}
		} else if !errors.Is(ierr, gorm.ErrRecordNotFound) {
			return nil, &models.Err{E: fmt.Errorf("查询 OIDC 绑定失败: %w", ierr), C: native.RespCode_DB_ERROR}
		}
		if !oidcBool(cfg.Auth.OIDC.LinkExistingByUsername, true) {
			return nil, &models.Err{
				E: fmt.Errorf("本地已存在同名用户 %s，但未开启按用户名关联；请管理员先处理", username),
				C: native.RespCode_PERMISSION_DENIED,
			}
		}
		if err := db.CreateOIDCIdentity(&db.UserOIDCIdentity{
			UserId: userID, Issuer: claims.Issuer, Subject: claims.Subject,
		}); err != nil {
			return nil, &models.Err{E: fmt.Errorf("保存 OIDC 绑定失败: %w", err), C: native.RespCode_DB_ERROR}
		}
		oidcApplyAdmin(u, claims)
		return u, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, &models.Err{E: fmt.Errorf("查询本地用户失败: %w", err), C: native.RespCode_DB_ERROR}
	}

	if !oidcBool(cfg.Auth.OIDC.AutoCreateUsers, true) {
		return nil, &models.Err{
			E: fmt.Errorf("本地不存在 OIDC 用户 %s，且未开启自动创建；请联系管理员", username),
			C: native.RespCode_PERMISSION_DENIED,
		}
	}

	userID := uuid.New().String()
	email := claims.Email
	avatar := ""
	admin := false
	zero := ""
	u = &entity.UserORM{
		UserId:       &userID,
		Username:     &username,
		PasswordHash: &zero, // 无本地密码；OIDC 用户由 Authentik 认证
		Email:        &email,
		IsAdmin:      &admin,
		Avatar:       &avatar,
	}
	if err := db.CreateUser(u); err != nil {
		return nil, &models.Err{E: fmt.Errorf("创建本地用户失败: %w", err), C: native.RespCode_DB_ERROR}
	}
	if err := db.CreateOIDCIdentity(&db.UserOIDCIdentity{
		UserId: userID, Issuer: claims.Issuer, Subject: claims.Subject,
	}); err != nil {
		// 并发首次登录：另一个请求已建好绑定则复用，否则保留用户但报错。
		if ident, gerr := db.GetOIDCIdentity(claims.Issuer, claims.Subject); gerr == nil {
			if got, uerr := db.GetUserByID(ident.UserId); uerr == nil {
				return got, nil
			}
		}
		return nil, &models.Err{E: fmt.Errorf("保存 OIDC 绑定失败: %w", err), C: native.RespCode_DB_ERROR}
	}
	created = true
	oidcApplyAdmin(u, claims)

	if created && len(cfg.Auth.OIDC.DefaultProviderIDs) > 0 {
		if _, mErr := assignRootDir(ctx, userID, cfg.Auth.OIDC.DefaultProviderIDs); mErr != nil {
			// 用户已建好，引导失败不阻断登录；管理员仍可在后台分配根目录。
			llog.C(ctx).Warnf("oidc onboarding: assign root dir for user %s failed: %v", username, mErr.E)
		}
	}
	return u, nil
}

func oidcApplyAdmin(u *entity.UserORM, claims *oidcflow.Claims) {
	if u == nil || !oidcInAdminGroup(claims) {
		return
	}
	if db.IsAdmin(derefStr(u.UserId)) {
		return
	}
	if err := db.SetAdmin(derefStr(u.UserId), true); err != nil {
		llog.L().Warnf("oidc: mark admin for user %s failed: %v", derefStr(u.Username), err)
		return
	}
	trueVal := true
	u.IsAdmin = &trueVal
}

// OIDCLogin 解析 OIDC 用户并签发 PFM 本地 JWT。
func OIDCLogin(ctx context.Context, claims *oidcflow.Claims) (token string, user *entity.UserORM, err *models.Err) {
	u, mErr := OIDCResolveUser(ctx, claims)
	if mErr != nil {
		return "", nil, mErr
	}
	token, ierr := auth.GetLocalAuth().IssueToken(u)
	if ierr != nil {
		return "", nil, &models.Err{E: ierr, C: native.RespCode_INTERNAL_ERROR}
	}
	return token, u, nil
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
