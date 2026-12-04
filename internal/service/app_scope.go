package service

import (
	"context"
	"errors"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/pkg/llog"
	"github.com/jenken827/pfm/utils"
)

// appSubtreeMaxDepth 祖先上溯的最大层数。
//
// PFM 的目录树很浅（个人网盘 + 应用命名空间），64 层足够；超过上限一律拒绝，
// 既防环（脏数据里 parent_id 成环）也防深树拖慢鉴权。
const appSubtreeMaxDepth = 64

// AuthorizeAppFile 应用凭据的**唯一授权入口**：这个 file_id 是否在凭据命名空间内、
// 且允许该动作。
//
// 为什么必须有这一层：UserContext.RootFileID 在现有 REST 里不是授权边界——它只在
// parent_id 为空时用来解析默认根，checkOwnership 只比对 owner_id。也就是说"把凭据
// 根目录设成某子树"这件事本身不限制任何东西：拿到 app 令牌的调用方仍可传任意
// parent_id 在自己账户整棵树里读写。所以每个接受 file_id / parent_id 的 app 入口
// 都必须先过这里。
//
// 返回的 code 刻意做成"找不到"而不是"越权"：不向凭据持有者泄露子树外是否存在该 id。
func AuthorizeAppFile(ctx context.Context, fileID string, need auth.AppScopes) *models.Err {
	principal, err := appPrincipalOrErr(ctx)
	if err != nil {
		return err
	}
	if !principal.Scopes.Has(need) {
		return &models.Err{
			E: errors.New("app credential lacks required scope: " + need.String()),
			C: native.RespCode_PERMISSION_DENIED,
		}
	}
	if fileID == "" {
		return &models.Err{E: errors.New("file_id 必填"), C: native.RespCode_PARAMS_ERROR}
	}
	if !appSubtreeContains(principal, fileID) {
		return &models.Err{E: errors.New("文件不存在"), C: native.RespCode_NOT_FOUND}
	}
	return nil
}

// AuthorizeAppFolder 校验"可作为写入目标"的目录：在子树内 + 是目录。
func AuthorizeAppFolder(ctx context.Context, folderID string, need auth.AppScopes) *models.Err {
	if err := AuthorizeAppFile(ctx, folderID, need); err != nil {
		return err
	}
	file, err := db.GetFileByID(folderID)
	if err != nil || file == nil {
		return &models.Err{E: errors.New("目录不存在"), C: native.RespCode_NOT_FOUND}
	}
	if utils.DerefInt32(file.Type) != int32(native.FileType_FOLDER) {
		return &models.Err{E: errors.New("目标不是目录"), C: native.RespCode_PARAMS_ERROR}
	}
	return nil
}

// appPrincipalOrErr 取凭据身份（非 app 入口直接拒绝，不静默放行）
func appPrincipalOrErr(ctx context.Context) (*auth.AppPrincipal, *models.Err) {
	principal := auth.AppPrincipalFromCtx(ctx)
	if principal == nil || principal.UserID == "" || principal.RootFolderID == "" {
		return nil, &models.Err{E: errors.New("缺少应用凭据身份"), C: native.RespCode_TOKEN_INVALID}
	}
	return principal, nil
}

// appSubtreeContains 判断 fileID 是否在凭据命名空间内（含根本身）。
//
// 口径与归属校验一致：先要求 owner 匹配，再沿 parent_id 上溯命中 root。
func appSubtreeContains(principal *auth.AppPrincipal, fileID string) bool {
	file, err := db.GetFileByID(fileID)
	if err != nil || file == nil {
		return false
	}
	if utils.DerefString(file.OwnerId) != principal.UserID {
		return false
	}
	current := utils.DerefString(file.Id)
	for depth := 0; depth < appSubtreeMaxDepth && current != ""; depth++ {
		if current == principal.RootFolderID {
			return true
		}
		node, err := db.GetFileByID(current)
		if err != nil || node == nil {
			return false
		}
		current = utils.DerefString(node.ParentId)
	}
	llog.L().Warnf("app credential %d: file %s subtree walk exceeded %d levels",
		principal.CredentialID, fileID, appSubtreeMaxDepth)
	return false
}
