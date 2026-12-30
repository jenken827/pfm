package auth

import "github.com/jenken827/pfm/internal/config"

// LocalLoginEnabled 是否允许本地密码登录。
// 显式配置优先；未配置时启用 OIDC 默认关闭普通用户本地登录。
func LocalLoginEnabled() bool {
	cfg := config.GetConfig()
	if cfg == nil {
		return true
	}
	if cfg.Auth.Local.LoginEnabled != nil {
		return *cfg.Auth.Local.LoginEnabled
	}
	return !cfg.Auth.OIDC.Enabled
}

// OIDCEnabled 是否启用 Authentik/OIDC 登录
func OIDCEnabled() bool {
	cfg := config.GetConfig()
	return cfg != nil && cfg.Auth.OIDC.Enabled
}
