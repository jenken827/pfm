package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/pkg/llog"
	"github.com/jenken827/pfm/utils"
	"gorm.io/gorm"
)

// 应用接入凭据（App Credential）
//
// 与登录 JWT、MCP 令牌、WebDAV 账号并列的第三类长期凭据：给**自研业务应用**的
// 服务端用，让它们把附件字节交给 PFM，自己只留元数据。
//
// 与另外几类的分工：
//   - JWT：账户级、30 天、不可收窄——交给业务应用等于把整棵个人网盘和「签发长期
//     凭据」的能力一起交出去；
//   - MCP 令牌：只对 /mcp 生效，scope 是工具级，还带删除/分享/离线下载；
//   - WebDAV 账号：文件系统语义，PUT 不返回 file_id/hash，也拿不到预览票据；
//   - 本凭据：作用在 /api/app/** 这一个小面上，scope 是资源级，并绑定一棵子树。
//
// 库表 app_credentials 只存明文的 sha256，明文只在创建响应里出现一次；撤销 = 删行。
const (
	// AppTokenPrefix 令牌明文前缀（一眼可辨、日志可脱敏、互不可冒用）
	AppTokenPrefix = "pfm_app_"
	// appTokenRandomBytes 令牌随机部分长度（32 字节 → base64url 43 字符）
	appTokenRandomBytes = 32
	// appTokenLastUsedInterval last_used_at 的节流间隔（同一凭据每分钟最多写一次库）
	appTokenLastUsedInterval = time.Minute
	// AppCredentialDefaultTicketTTL 未指定时的票据上限（10 分钟，与预览票据一致）
	AppCredentialDefaultTicketTTL = 10 * time.Minute
	// AppCredentialMaxTicketTTL 票据上限的硬顶（再长就等于发长期 URL 了）
	AppCredentialMaxTicketTTL = time.Hour
)

// 应用凭据相关错误。调用方按 errors.Is 判断，不要匹配文案。
var (
	// ErrAppTokenInvalid 格式不对 / 前缀不符 / 缺少归属用户 / scope 串损坏
	ErrAppTokenInvalid = errors.New("app token invalid")
	// ErrAppTokenNotFound 凭据不存在或已被撤销
	ErrAppTokenNotFound = errors.New("app token not found or revoked")
	// ErrAppTokenExpired 凭据已过期
	ErrAppTokenExpired = errors.New("app token expired")
	// ErrAppCredentialDisabled 凭据被禁用（手动禁用或绑定目录失效自动禁用）
	ErrAppCredentialDisabled = errors.New("app credential disabled")
	// ErrAppCredentialRootInvalid 命名空间根不可用（不存在 / 已软删 / 不是目录 / 属主不符）
	ErrAppCredentialRootInvalid = errors.New("app credential root folder unavailable")
)

// AppScopes 资源级权限位，默认全空（= 全拒）。
type AppScopes uint8

const (
	// AppScopeRead 读：stat / content / 缩略图
	AppScopeRead AppScopes = 1 << iota
	// AppScopeWrite 写：上传 / 建目录
	AppScopeWrite
	// AppScopeDelete 删：只进回收站
	AppScopeDelete
	// AppScopeTicket 票据：为单个文件签短期票据
	AppScopeTicket
)

// appScopeNames scope 位与名字的对应（顺序即 String() 的规范顺序）
var appScopeNames = []struct {
	bit  AppScopes
	name string
}{
	{AppScopeRead, "read"},
	{AppScopeWrite, "write"},
	{AppScopeDelete, "delete"},
	{AppScopeTicket, "ticket"},
}

// ParseAppScopes 解析逗号分隔的 scope 串；未知名字报错（不静默忽略）。
func ParseAppScopes(raw string) (AppScopes, error) {
	var out AppScopes
	for _, part := range strings.Split(raw, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			continue
		}
		matched := false
		for _, item := range appScopeNames {
			if item.name == name {
				out |= item.bit
				matched = true
				break
			}
		}
		if !matched {
			return 0, fmt.Errorf("未知的 scope: %q", name)
		}
	}
	return out, nil
}

// Has 判断是否包含全部需要的位。
func (s AppScopes) Has(need AppScopes) bool { return s&need == need }

// IsZero 是否一个权限都没有（签发时拒绝这种凭据）。
func (s AppScopes) IsZero() bool { return s == 0 }

// String 输出规范顺序的 scope 串（空集为空串）。
func (s AppScopes) String() string {
	names := make([]string, 0, len(appScopeNames))
	for _, item := range appScopeNames {
		if s&item.bit != 0 {
			names = append(names, item.name)
		}
	}
	return strings.Join(names, ",")
}

// AppPrincipal 一次 app 调用的身份与权限（凭据校验通过后填充）。
type AppPrincipal struct {
	// CredentialID 凭据主键（审计只记 id，不记明文）
	CredentialID uint32
	// ClientID 应用标识（homekeeper / dailyjottings…）
	ClientID string
	// Name 凭据标签（展示 / 日志）
	Name string
	// UserID 归属用户（UUID，与 files.owner_id 同口径）
	UserID string
	// Scopes 允许的动作位
	Scopes AppScopes
	// RootFolderID 命名空间根（空串不应出现：签发时强制要求）
	RootFolderID string
	// MaxTicketTTL 本凭据允许签发的票据最长有效期
	MaxTicketTTL time.Duration
}

// appPrincipalCtxKey context 中存放 *AppPrincipal 的键
type appPrincipalCtxKey struct{}

// WithAppPrincipal 把凭据身份放进 context（只有 AppAuthMiddleware 会调用）。
func WithAppPrincipal(ctx context.Context, principal *AppPrincipal) context.Context {
	return context.WithValue(ctx, appPrincipalCtxKey{}, principal)
}

// AppPrincipalFromCtx 取出凭据身份；非 app 入口返回 nil。
func AppPrincipalFromCtx(ctx context.Context) *AppPrincipal {
	v, _ := ctx.Value(appPrincipalCtxKey{}).(*AppPrincipal)
	return v
}

// GenerateAppToken 生成令牌明文与其哈希。
//
// 明文形如 pfm_app_<43 字符 base64url>，只应出现在签发响应 / 创建命令的输出里；
// 返回的 hash 是完整明文（含前缀）的 sha256 小写十六进制。
func GenerateAppToken() (plain string, hash string, err error) {
	buf := make([]byte, appTokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("生成应用令牌随机数失败: %w", err)
	}
	plain = AppTokenPrefix + base64.RawURLEncoding.EncodeToString(buf)
	return plain, HashAppToken(plain), nil
}

// HashAppToken 计算令牌明文的 sha256（与签发时同一口径）。
func HashAppToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// VerifyAppToken 校验令牌并返回调用者身份。
//
// 校验顺序：格式 → 查库（唯一索引）→ 启用 → 过期 → 归属 → 命名空间根。
// 根目录失效时顺手把凭据自动禁用（与 WebDAV 账号「目录没了就禁用」同策略），
// 这样列表里能直接看出原因，而不是每次请求都只回一句无效。
func VerifyAppToken(raw string) (*AppPrincipal, error) {
	token := strings.TrimSpace(raw)
	if token == "" || !strings.HasPrefix(token, AppTokenPrefix) {
		return nil, ErrAppTokenInvalid
	}

	orm, err := db.GetAppCredentialByHash(HashAppToken(token))
	if err != nil {
		// 只有"查不到"才是令牌失效；连接类故障要说清楚，否则会把 DB 故障伪装成"令牌无效"。
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAppTokenNotFound
		}
		return nil, fmt.Errorf("查询应用凭据失败: %w", err)
	}
	if err := checkAppCredentialUsable(orm); err != nil {
		return nil, err
	}

	principal := newAppPrincipal(orm)
	principal.Scopes, err = ParseAppScopes(utils.DerefString(orm.Scopes))
	if err != nil {
		return nil, ErrAppTokenInvalid
	}
	if err := checkAppCredentialRoot(principal); err != nil {
		return nil, err
	}

	TouchAppCredentialLastUsed(principal.CredentialID)
	return principal, nil
}

// newAppPrincipal 把库行转成运行时身份（不含 scope 解析与根目录校验）。
func newAppPrincipal(orm *entity.AppCredentialORM) *AppPrincipal {
	return &AppPrincipal{
		CredentialID: utils.DerefUint32(orm.Id),
		ClientID:     utils.DerefString(orm.ClientId),
		Name:         utils.DerefString(orm.Name),
		UserID:       utils.DerefString(orm.OwnerId),
		RootFolderID: utils.DerefString(orm.RootFolderId),
		MaxTicketTTL: ticketTTLOf(orm),
	}
}

// checkAppCredentialUsable 状态检查：启用 / 过期 / 归属 / 根目录非空。
func checkAppCredentialUsable(orm *entity.AppCredentialORM) error {
	if !utils.DerefBool(orm.Enabled) {
		reason := utils.DerefString(orm.DisabledReason)
		if reason == "" {
			return ErrAppCredentialDisabled
		}
		return fmt.Errorf("%w: %s", ErrAppCredentialDisabled, reason)
	}
	if orm.ExpiresAt != nil && !orm.ExpiresAt.After(time.Now()) {
		return ErrAppTokenExpired
	}
	if utils.DerefString(orm.OwnerId) == "" || utils.DerefString(orm.RootFolderId) == "" {
		return ErrAppTokenInvalid
	}
	return nil
}

// ticketTTLOf 取凭据的票据上限（未设置或越界时收敛到默认/硬顶）。
func ticketTTLOf(orm *entity.AppCredentialORM) time.Duration {
	ttl := time.Duration(utils.DerefUint32(orm.MaxTicketTtlSeconds)) * time.Second
	if ttl <= 0 {
		return AppCredentialDefaultTicketTTL
	}
	if ttl > AppCredentialMaxTicketTTL {
		return AppCredentialMaxTicketTTL
	}
	return ttl
}

// checkAppCredentialRoot 命名空间根必须存在、未软删、是目录、属主一致；
// 失效则自动禁用凭据（不自动恢复）。
func checkAppCredentialRoot(principal *AppPrincipal) error {
	if principal.RootFolderID == "" {
		disableAppCredential(principal.CredentialID, "命名空间根目录为空")
		return ErrAppCredentialRootInvalid
	}
	folder, err := db.GetFileByID(principal.RootFolderID)
	if err != nil || folder == nil {
		disableAppCredential(principal.CredentialID, "命名空间根目录不存在或已被删除")
		return ErrAppCredentialRootInvalid
	}
	if utils.DerefString(folder.OwnerId) != principal.UserID {
		disableAppCredential(principal.CredentialID, "命名空间根目录不属于凭据归属用户")
		return ErrAppCredentialRootInvalid
	}
	if utils.DerefInt32(folder.Type) != int32(native.FileType_FOLDER) {
		disableAppCredential(principal.CredentialID, "命名空间根不是目录")
		return ErrAppCredentialRootInvalid
	}
	return nil
}

// disableAppCredential 自动禁用并记原因（写失败只 warn，不影响本次拒绝）。
func disableAppCredential(id uint32, reason string) {
	if id == 0 {
		return
	}
	if err := db.DisableAppCredential(id, reason); err != nil {
		llog.L().Warnf("自动禁用应用凭据 %d 失败: %v", id, err)
	}
}

var (
	appLastUsedMu sync.Mutex
	appLastUsed   = map[uint32]time.Time{}
)

// TouchAppCredentialLastUsed 节流更新 last_used_at。
//
// 鉴权是热路径，每分钟每个凭据最多写一次库；写失败只 warn，不影响本次调用。
func TouchAppCredentialLastUsed(id uint32) {
	if id == 0 {
		return
	}
	now := time.Now()
	appLastUsedMu.Lock()
	last, ok := appLastUsed[id]
	if ok && now.Sub(last) < appTokenLastUsedInterval {
		appLastUsedMu.Unlock()
		return
	}
	appLastUsed[id] = now
	appLastUsedMu.Unlock()

	if err := db.UpdateAppCredentialLastUsed(id, now); err != nil {
		llog.L().Warnf("更新应用凭据 %d 的最后使用时间失败: %v", id, err)
	}
}
