package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/pkg/llog"
	"github.com/jenken827/pfm/utils"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

// 应用凭据管理（/api/app-credential/**，JWT 自助）
//
// 归属固定取当前登录用户：普通用户给自己签，管理员也走同一条路——凭据等于长期
// 凭证，代签等于替别人保管钥匙。管理员的特权只有"能查别人"（排障用），不在签发上扩张。

const (
	// appCredentialNameMax 标签长度上限（与表里的 size:64 一致）
	appCredentialNameMax = 64
	// appCredentialClientMax 应用标识长度上限（与表里的 size:32 一致）
	appCredentialClientMax = 32
	// appCredentialExpiresDaysMax 有效期上限（天）
	appCredentialExpiresDaysMax = 3650
	// appTicketTTLMin 票据下限（秒）：太短等于没法用
	appTicketTTLMin = 30
)

// appClientIDPattern 应用标识只允许小写字母/数字/下划线/中划线（会进日志与路径名）
var appClientIDPattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

// CreateAppCredential 签发应用凭据（明文只在返回值里出现一次）
func CreateAppCredential(ctx context.Context, req *native.CreateAppCredentialReq) (*native.CreateAppCredentialResp, *models.Err) {
	ownerID := getCurrentUserIDFromCtx(ctx)
	if ownerID == "" {
		return nil, unauthorizedErr()
	}
	clientID, err := normalAppClientID(req.GetClientId())
	if err != nil {
		return nil, err
	}
	scopes, parseErr := auth.ParseAppScopes(req.GetScopes())
	if parseErr != nil {
		return nil, &models.Err{E: parseErr, C: native.RespCode_PARAMS_ERROR}
	}
	if scopes.IsZero() {
		return nil, &models.Err{
			E: errors.New("至少要给一个 scope（read/write/delete/ticket）"),
			C: native.RespCode_PARAMS_ERROR,
		}
	}
	rootID, rootErr := validateAppRootFolder(ctx, ownerID, req.GetRootFolderId())
	if rootErr != nil {
		return nil, rootErr
	}
	ttl, ttlErr := normalAppTicketTTL(req.GetMaxTicketTtlSeconds())
	if ttlErr != nil {
		return nil, ttlErr
	}

	plain, hash, genErr := auth.GenerateAppToken()
	if genErr != nil {
		return nil, &models.Err{E: genErr, C: native.RespCode_INTERNAL_ERROR}
	}

	row := &entity.AppCredentialORM{
		OwnerId:             strPtr(ownerID),
		ClientId:            strPtr(clientID),
		Name:                strPtr(appCredentialName(req.GetName(), clientID)),
		TokenHash:           strPtr(hash),
		Scopes:              strPtr(scopes.String()),
		RootFolderId:        strPtr(rootID),
		MaxTicketTtlSeconds: utils.Uint32Ptr(uint32(ttl.Seconds())),
		Enabled:             utils.BoolPtr(true),
		DisabledReason:      strPtr(""),
	}
	if days := req.GetExpiresInDays(); days > 0 {
		if days > appCredentialExpiresDaysMax {
			days = appCredentialExpiresDaysMax
		}
		expiresAt := time.Now().Add(time.Duration(days) * 24 * time.Hour)
		row.ExpiresAt = &expiresAt
	}
	if createErr := db.CreateAppCredential(row); createErr != nil {
		return nil, &models.Err{E: createErr, C: native.RespCode_INTERNAL_ERROR}
	}

	infos, infoErr := buildAppCredentialInfos([]*entity.AppCredentialORM{row})
	if infoErr != nil {
		return nil, infoErr
	}
	resp := &native.CreateAppCredentialResp{Plaintext: strPtr(plain)}
	if len(infos) == 1 {
		resp.Credential = infos[0]
	}
	return resp, nil
}

// ListAppCredentials 列出凭据：普通用户只看到自己的，管理员可以指定 owner_id 查别人
func ListAppCredentials(ctx context.Context, req *native.ListAppCredentialsReq) (*native.ListAppCredentialsResp, *models.Err) {
	ownerID := getCurrentUserIDFromCtx(ctx)
	if ownerID == "" {
		return nil, unauthorizedErr()
	}
	target := strings.TrimSpace(req.GetOwnerId())
	if target != "" && target != ownerID {
		if !isAdminUser(ctx) {
			return nil, &models.Err{E: errors.New("只能查看自己的凭据"), C: native.RespCode_PERMISSION_DENIED}
		}
		ownerID = target
	}
	rows, err := db.ListAppCredentials(ownerID)
	if err != nil {
		return nil, &models.Err{E: err, C: native.RespCode_INTERNAL_ERROR}
	}
	infos, infoErr := buildAppCredentialInfos(rows)
	if infoErr != nil {
		return nil, infoErr
	}
	return &native.ListAppCredentialsResp{Credentials: infos}, nil
}

// RevokeAppCredential 撤销凭据（删行即失效）
func RevokeAppCredential(ctx context.Context, req *native.RevokeAppCredentialReq) *models.Err {
	ownerID := getCurrentUserIDFromCtx(ctx)
	if ownerID == "" {
		return unauthorizedErr()
	}
	if req.GetId() == 0 {
		return &models.Err{E: errors.New("缺少凭据 id"), C: native.RespCode_PARAMS_ERROR}
	}
	row, err := db.GetAppCredentialByID(req.GetId())
	if err != nil {
		return &models.Err{E: errors.New("凭据不存在"), C: native.RespCode_NOT_FOUND}
	}
	if utils.DerefString(row.OwnerId) != ownerID && !isAdminUser(ctx) {
		return &models.Err{E: errors.New("只能撤销自己的凭据"), C: native.RespCode_PERMISSION_DENIED}
	}
	if _, delErr := db.DeleteAppCredential(req.GetId()); delErr != nil {
		return &models.Err{E: delErr, C: native.RespCode_INTERNAL_ERROR}
	}
	return nil
}

// DisableAppCredentialsForDeletedRoots 命名空间根被删后自动禁用相关凭据。
//
// 与 DisableWebdavAccountsForDeletedRoots 同一策略：删除成功后调一次，列表里立刻显示
// 失效原因；目录从回收站恢复**不会**自动重新启用（要用户手动开）。
func DisableAppCredentialsForDeletedRoots(ctx context.Context, rootIDs []string) {
	if err := db.DisableAppCredentialsForDeletedRoots(rootIDs); err != nil {
		llog.C(ctx).Warnf("自动禁用应用凭据失败（根目录 %v）: %v", rootIDs, err)
	}
}

// normalAppClientID 校验并规范化应用标识
func normalAppClientID(raw string) (string, *models.Err) {
	clientID := strings.ToLower(strings.TrimSpace(raw))
	if clientID == "" {
		return "", &models.Err{E: errors.New("client_id 必填（如 homekeeper）"), C: native.RespCode_PARAMS_ERROR}
	}
	if len(clientID) > appCredentialClientMax || !appClientIDPattern.MatchString(clientID) {
		return "", &models.Err{
			E: fmt.Errorf("client_id 只能用小写字母/数字/下划线/中划线，且不超过 %d 字节", appCredentialClientMax),
			C: native.RespCode_PARAMS_ERROR,
		}
	}
	return clientID, nil
}

// appCredentialName 标签为空时回退成 client_id
func appCredentialName(raw, clientID string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		name = clientID
	}
	if len(name) > appCredentialNameMax {
		name = name[:appCredentialNameMax]
	}
	return name
}

// normalAppTicketTTL 票据上限：0 = 默认 10 分钟，其余收敛到 [30s, 1h]
func normalAppTicketTTL(seconds uint32) (time.Duration, *models.Err) {
	if seconds == 0 {
		return auth.AppCredentialDefaultTicketTTL, nil
	}
	ttl := time.Duration(seconds) * time.Second
	if ttl < appTicketTTLMin*time.Second {
		return 0, &models.Err{
			E: fmt.Errorf("票据有效期太短（最少 %d 秒）", appTicketTTLMin),
			C: native.RespCode_PARAMS_ERROR,
		}
	}
	if ttl > auth.AppCredentialMaxTicketTTL {
		ttl = auth.AppCredentialMaxTicketTTL
	}
	return ttl, nil
}

// validateAppRootFolder 命名空间根：必须是当前用户名下的目录（不能是文件、不能是别人的）
func validateAppRootFolder(ctx context.Context, ownerID, rootID string) (string, *models.Err) {
	rootID = strings.TrimSpace(rootID)
	if rootID == "" {
		return "", &models.Err{
			E: errors.New("root_folder_id 必填：应用只能看到这棵子树"),
			C: native.RespCode_PARAMS_ERROR,
		}
	}
	if !CheckOwnership(ctx, rootID) {
		return "", &models.Err{
			E: errors.New("命名空间根目录不存在或不属于当前用户"),
			C: native.RespCode_PERMISSION_DENIED,
		}
	}
	file, err := db.GetFileByID(rootID)
	if err != nil || file == nil {
		return "", &models.Err{E: errors.New("命名空间根目录不存在"), C: native.RespCode_NOT_FOUND}
	}
	if utils.DerefInt32(file.Type) != int32(native.FileType_FOLDER) {
		return "", &models.Err{E: errors.New("命名空间根必须是目录"), C: native.RespCode_PARAMS_ERROR}
	}
	if utils.DerefString(file.OwnerId) != ownerID {
		return "", &models.Err{E: errors.New("命名空间根不属于当前用户"), C: native.RespCode_PERMISSION_DENIED}
	}
	return rootID, nil
}

// buildAppCredentialInfos ORM → 对外视图（脱敏：不含 token_hash）
func buildAppCredentialInfos(rows []*entity.AppCredentialORM) ([]*native.AppCredentialInfo, *models.Err) {
	infos := make([]*native.AppCredentialInfo, 0, len(rows))
	resolver := db.NewFilePathResolver()
	userRoots := make(map[string]string)
	for _, row := range rows {
		info := &native.AppCredentialInfo{
			Id:                  row.Id,
			ClientId:            row.ClientId,
			Name:                row.Name,
			OwnerId:             row.OwnerId,
			Scopes:              row.Scopes,
			RootFolderId:        row.RootFolderId,
			Enabled:             row.Enabled,
			DisabledReason:      row.DisabledReason,
			MaxTicketTtlSeconds: row.MaxTicketTtlSeconds,
		}
		if row.CreatedAt != nil {
			info.CreatedAt = timestamppb.New(*row.CreatedAt)
		}
		if row.ExpiresAt != nil {
			info.ExpiresAt = timestamppb.New(*row.ExpiresAt)
			info.Expired = utils.BoolPtr(!row.ExpiresAt.After(time.Now()))
		}
		if row.LastUsedAt != nil {
			info.LastUsedAt = timestamppb.New(*row.LastUsedAt)
		}
		if ownerID := utils.DerefString(row.OwnerId); ownerID != "" {
			if user, err := db.GetUserByID(ownerID); err == nil {
				info.OwnerName = user.Username
			}
			if path, err := folderDisplayPath(resolver, userRoots, ownerID, utils.DerefString(row.RootFolderId)); err == nil {
				info.RootFolderPath = strPtr(path)
			}
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// folderDisplayPath 把目录 ID 拼成相对用户根的 "/a/b" 形式。
//
// 用户根目录在库里是一个以 UUID 命名的隐藏节点，展示时要从结果里去掉；
// 凭据根本身就是用户根时返回 "/"。resolver / userRoots 由调用方复用，
// 避免同一批凭据对同一 owner 反复查 user_spaces。
func folderDisplayPath(resolver *db.FilePathResolver, userRoots map[string]string, ownerID, folderID string) (string, error) {
	if folderID == "" {
		return "", gorm.ErrRecordNotFound
	}
	stopAt, ok := userRoots[ownerID]
	if !ok {
		if space, err := db.GetUserSpaceByUserID(ownerID); err == nil && space != nil {
			stopAt = utils.DerefString(space.RootFileId)
		}
		userRoots[ownerID] = stopAt
	}
	if stopAt == "" {
		return "", gorm.ErrRecordNotFound
	}
	path, err := resolver.DirPath(folderID, stopAt)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", gorm.ErrRecordNotFound
	}
	return path, nil
}
