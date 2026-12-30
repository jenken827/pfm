// Package oidcflow 实现 OIDC 授权码 + PKCE 登录流程。
//
// 设计目标：客户端不接触 Authentik token，也不要求移动端注册自定义 URL scheme。
// 流程是“start -> 浏览器登录 -> 后端回调 -> 客户端轮询领取本地 JWT”：
//   - Start 返回 login_id 与 Authentik 授权地址；
//   - 浏览器完成登录后 Authentik 回调本服务 /auth/oidc/callback；
//   - 回调换到 ID token，由业务层找到/创建本地用户并签发本应用 JWT；
//   - 客户端用 login_id 轮询 /auth/oidc/poll 领取 JWT（一次性）。
//
// 状态只放进程内存，TTL 10 分钟；服务重启后未完成的登录需要重来。
package oidcflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	loginTTL = 10 * time.Minute

	StatusPending  = "pending"
	StatusOK       = "ok"
	StatusError    = "error"
	StatusNotFound = "not_found"
)

// Config OIDC 连接配置（由调用方从应用配置转换）
type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
}

// Claims 从 ID token 提取的业务相关声明
type Claims struct {
	Issuer   string
	Subject  string
	Username string
	Name     string
	Email    string
	Groups   []string
	Raw      map[string]any
}

// Result 轮询结果
type Result struct {
	Status    string `json:"status"`
	Token     string `json:"token,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Username  string `json:"username,omitempty"`
	Error     string `json:"error,omitempty"`
}

type pending struct {
	loginID  string
	state    string
	nonce    string
	verifier string
	next     string
	expires  time.Time
}

// Flow OIDC 登录流程管理器
type resultEntry struct {
	result  Result
	expires time.Time
}

// Flow OIDC 登录流程管理器
type Flow struct {
	cfg   Config
	mu    sync.Mutex
	prov  *oidc.Provider
	auth  *oauth2.Config
	verif *oidc.IDTokenVerifier

	byState map[string]*pending
	byLogin map[string]*pending
	results map[string]resultEntry
}

// New 创建流程管理器；Discover 延迟到第一次 Start/Callback，便于 Authentik 暂不可用时服务仍能启动。
func New(cfg Config) *Flow {
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURL = strings.TrimSpace(cfg.RedirectURL)
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	return &Flow{
		cfg:     cfg,
		byState: make(map[string]*pending),
		byLogin: make(map[string]*pending),
		results: make(map[string]resultEntry),
	}
}

func (f *Flow) ensure(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prov != nil {
		return nil
	}
	if f.cfg.Issuer == "" || f.cfg.ClientID == "" || f.cfg.RedirectURL == "" {
		return errors.New("OIDC 配置不完整（issuer/client_id/redirect_url 必填）")
	}
	prov, err := oidc.NewProvider(ctx, f.cfg.Issuer)
	if err != nil {
		return fmt.Errorf("OIDC discovery 失败: %w", err)
	}
	f.prov = prov
	f.auth = &oauth2.Config{
		ClientID:     f.cfg.ClientID,
		ClientSecret: f.cfg.ClientSecret,
		Endpoint:     prov.Endpoint(),
		RedirectURL:  f.cfg.RedirectURL,
		Scopes:       f.cfg.Scopes,
	}
	f.verif = prov.Verifier(&oidc.Config{ClientID: f.cfg.ClientID})
	return nil
}

// Start 创建一个登录请求，返回 login_id 与 Authentik 授权地址。
// next 为空表示 API 客户端轮询取 token；非空表示浏览器流程，回调后跳回 next。
func (f *Flow) Start(ctx context.Context, next string) (loginID, authURL string, err error) {
	if err := f.ensure(ctx); err != nil {
		return "", "", err
	}
	loginID, err = randomToken(32)
	if err != nil {
		return "", "", err
	}
	state, err := randomToken(32)
	if err != nil {
		return "", "", err
	}
	nonce, err := randomToken(32)
	if err != nil {
		return "", "", err
	}
	verifier, err := randomToken(48)
	if err != nil {
		return "", "", err
	}
	challenge := pkceChallenge(verifier)

	f.mu.Lock()
	f.cleanupLocked()
	// 拒绝无限增长：每个 IP 的暴力请求由 HTTP 限流挡住，这里再兜一层总量。
	if len(f.byLogin) > 4096 {
		f.mu.Unlock()
		return "", "", errors.New("登录请求过多，请稍后再试")
	}
	p := &pending{
		loginID:  loginID,
		state:    state,
		nonce:    nonce,
		verifier: verifier,
		next:     sanitizeNext(next),
		expires:  time.Now().Add(loginTTL),
	}
	f.byState[state] = p
	f.byLogin[loginID] = p
	f.mu.Unlock()

	url := f.auth.AuthCodeURL(state,
		oidc.Nonce(nonce),
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)
	return loginID, url, nil
}

// Callback 用回调 code+state 换 ID token 并解析 claims。
// 成功或失败都会消费 state；失败时同时写入轮询结果。
func (f *Flow) Callback(ctx context.Context, code, state string) (claims *Claims, loginID, next string, err error) {
	if err := f.ensure(ctx); err != nil {
		return nil, "", "", err
	}
	f.mu.Lock()
	f.cleanupLocked()
	p, ok := f.byState[state]
	if ok {
		delete(f.byState, state)
		delete(f.byLogin, p.loginID)
	}
	f.mu.Unlock()
	if !ok {
		return nil, "", "", errors.New("登录请求不存在或已过期，请重新发起登录")
	}
	loginID, next = p.loginID, p.next

	fail := func(e error) (*Claims, string, string, error) {
		f.Fail(loginID, e.Error())
		return nil, loginID, next, e
	}

	tok, err := f.auth.Exchange(ctx, code, oauth2.SetAuthURLParam("code_verifier", p.verifier))
	if err != nil {
		return fail(fmt.Errorf("OIDC 换取 token 失败: %w", err))
	}
	rawIDToken, ok := tok.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return fail(errors.New("OIDC 响应缺少 id_token"))
	}
	idToken, err := f.verif.Verify(ctx, rawIDToken)
	if err != nil {
		return fail(fmt.Errorf("OIDC id_token 校验失败: %w", err))
	}
	// 防重放/注入：回调的 id_token nonce 必须与本次登录请求一致。
	if idToken.Nonce != p.nonce {
		return fail(errors.New("OIDC id_token nonce 不匹配"))
	}
	var c struct {
		Subject           string   `json:"sub"`
		Issuer            string   `json:"iss"`
		PreferredUsername string   `json:"preferred_username"`
		Name              string   `json:"name"`
		Email             string   `json:"email"`
		Groups            []string `json:"groups"`
	}
	if err := idToken.Claims(&c); err != nil {
		return fail(fmt.Errorf("OIDC claims 解析失败: %w", err))
	}
	raw := map[string]any{}
	_ = idToken.Claims(&raw)
	username := strings.TrimSpace(c.PreferredUsername)
	if username == "" {
		username = strings.TrimSpace(c.Name)
	}
	if username == "" && c.Email != "" {
		if i := strings.Index(c.Email, "@"); i > 0 {
			username = c.Email[:i]
		}
	}
	if username == "" {
		sub := c.Subject
		if len(sub) > 8 {
			sub = sub[:8]
		}
		username = "oidc_" + sub
	}
	if c.Subject == "" {
		return fail(errors.New("OIDC id_token 缺少 sub"))
	}
	iss := c.Issuer
	if iss == "" {
		iss = f.cfg.Issuer
	}
	return &Claims{
		Issuer:   strings.TrimRight(iss, "/"),
		Subject:  c.Subject,
		Username: username,
		Name:     strings.TrimSpace(c.Name),
		Email:    strings.TrimSpace(c.Email),
		Groups:   c.Groups,
		Raw:      raw,
	}, loginID, next, nil
}

// Complete 写入登录成功结果；浏览器流程可以也调用，便于统一清理。
func (f *Flow) Complete(loginID, token string, expiresAt int64, userID, username string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results[loginID] = resultEntry{result: Result{
		Status: StatusOK, Token: token, ExpiresAt: expiresAt, UserID: userID, Username: username,
	}, expires: time.Now().Add(loginTTL)}
}

// FailState 按回调 state 标记登录失败（Authentik 直接返回 error 时使用）。
func (f *Flow) FailState(state, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.byState[state]
	if !ok {
		return
	}
	delete(f.byState, state)
	delete(f.byLogin, p.loginID)
	f.results[p.loginID] = resultEntry{result: Result{Status: StatusError, Error: message}, expires: time.Now().Add(loginTTL)}
}

// Fail 写入登录失败结果。
func (f *Flow) Fail(loginID, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results[loginID] = resultEntry{result: Result{Status: StatusError, Error: message}, expires: time.Now().Add(loginTTL)}
}

// Poll 客户端轮询：pending 保持，ok/error 读取一次后删除。
func (f *Flow) Poll(loginID string) Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanupLocked()
	if r, ok := f.results[loginID]; ok {
		delete(f.results, loginID)
		return r.result
	}
	if p, ok := f.byLogin[loginID]; ok && time.Now().Before(p.expires) {
		return Result{Status: StatusPending}
	}
	return Result{Status: StatusNotFound}
}

// Cancel 丢弃未完成/已完成登录（登出或显式取消时用）。
func (f *Flow) Cancel(loginID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.byLogin[loginID]; ok {
		delete(f.byState, p.state)
		delete(f.byLogin, loginID)
	}
	delete(f.results, loginID)
}

func (f *Flow) cleanupLocked() {
	now := time.Now()
	for state, p := range f.byState {
		if now.After(p.expires) {
			delete(f.byState, state)
			delete(f.byLogin, p.loginID)
			delete(f.results, p.loginID)
		}
	}
	for id, r := range f.results {
		if now.After(r.expires) {
			delete(f.results, id)
		}
	}
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// sanitizeNext 只接受站内相对路径，避免回调后的开放重定向。
func sanitizeNext(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n\t") {
		return ""
	}
	return next
}
