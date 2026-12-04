package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/utils"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// 应用接入的业务动作（/api/app/**）
//
// 全部经 AuthorizeAppFile / AuthorizeAppFolder 收口，再委托给既有 service：
// 上传走 UploadSmall（秒传、同名覆盖、落盘分发、容量统计都不重写），
// 删除走 DeleteFile（软删进回收站），读取走 GetFileStream（在 api 层流式转发）。
// 这一层只做"身份 + 命名空间 + 入参"三件事，不碰存储链路。

const (
	// appUploadNameMax 文件名长度上限（与 files.name 的列宽一致）
	appUploadNameMax = 255
	// appDeleteBatchMax 单次删除上限（防止一个请求把整棵树扫一遍）
	appDeleteBatchMax = 100
)

// AppWhoAmI 凭据自检（SDK 握手 / 排障用）
func AppWhoAmI(ctx context.Context) (*native.AppWhoAmIResp, *models.Err) {
	principal, err := appPrincipalOrErr(ctx)
	if err != nil {
		return nil, err
	}
	return &native.AppWhoAmIResp{
		CredentialId:        utils.Uint32Ptr(principal.CredentialID),
		ClientId:            strPtr(principal.ClientID),
		Name:                strPtr(principal.Name),
		OwnerId:             strPtr(principal.UserID),
		RootFolderId:        strPtr(principal.RootFolderID),
		Scopes:              strPtr(principal.Scopes.String()),
		MaxTicketTtlSeconds: utils.Uint32Ptr(uint32(principal.MaxTicketTTL.Seconds())),
	}, nil
}

// AppEnsureDir 在命名空间根下按相对路径确保目录存在（mkdir -p）
func AppEnsureDir(ctx context.Context, req *native.AppEnsureDirReq) (*native.AppEnsureDirResp, *models.Err) {
	principal, err := appPrincipalOrErr(ctx)
	if err != nil {
		return nil, err
	}
	if !principal.Scopes.Has(auth.AppScopeWrite) {
		return nil, &models.Err{E: errors.New("凭据缺少 write scope"), C: native.RespCode_PERMISSION_DENIED}
	}
	relPath := strings.Trim(strings.TrimSpace(req.GetPath()), "/")
	if relPath == "" {
		return nil, &models.Err{E: errors.New("path 必填"), C: native.RespCode_PARAMS_ERROR}
	}
	folderID, ensureErr := ensureDirPathForOwner(principal.UserID, principal.RootFolderID, relPath)
	if ensureErr != nil {
		if errors.Is(ensureErr, errInvalidDirPath) {
			return nil, &models.Err{E: ensureErr, C: native.RespCode_PARAMS_ERROR}
		}
		return nil, &models.Err{E: ensureErr, C: native.RespCode_DB_ERROR}
	}
	return &native.AppEnsureDirResp{FolderId: strPtr(folderID)}, nil
}

// AppUploadSmall 小文件上传（≤10MB，BLAKE3 秒传）
func AppUploadSmall(ctx context.Context, req *native.AppUploadSmallReq) (*native.AppUploadSmallResp, *models.Err) {
	if err := AuthorizeAppFolder(ctx, req.GetParentId(), auth.AppScopeWrite); err != nil {
		return nil, err
	}
	name, err := normalAppUploadName(req.GetName())
	if err != nil {
		return nil, err
	}
	hash, err := normalAppHash(req.GetHash())
	if err != nil {
		return nil, err
	}
	content := req.GetContent()
	if len(content) == 0 {
		return nil, &models.Err{E: errors.New("content 为空"), C: native.RespCode_PARAMS_ERROR}
	}
	if size := req.GetSize(); size != uint64(len(content)) {
		return nil, &models.Err{
			E: fmt.Errorf("size(%d) 与 content 长度(%d) 不一致", size, len(content)),
			C: native.RespCode_PARAMS_ERROR,
		}
	}

	result, uploadErr := UploadSmall(ctx, &native.UploadSmallReq{
		Name:      strPtr(name),
		ParentId:  strPtr(req.GetParentId()),
		Size:      req.Size,
		Hash:      strPtr(hash),
		Content:   content,
		Overwrite: req.Overwrite,
	})
	if uploadErr != nil {
		return nil, uploadErr
	}
	return &native.AppUploadSmallResp{
		FileId: result.FileId,
		Name:   result.Name,
		Size:   result.Size,
		Hash:   result.Hash,
		Exists: result.Exists,
	}, nil
}

// AppFileStat 查文件元信息
func AppFileStat(ctx context.Context, req *native.AppFileStatReq) (*native.AppFileStatResp, *models.Err) {
	if err := AuthorizeAppFile(ctx, req.GetFileId(), auth.AppScopeRead); err != nil {
		return nil, err
	}
	file, dbErr := db.GetFileByID(req.GetFileId())
	if dbErr != nil || file == nil {
		return nil, &models.Err{E: errors.New("文件不存在"), C: native.RespCode_NOT_FOUND}
	}
	resp := &native.AppFileStatResp{
		FileId:   file.Id,
		ParentId: file.ParentId,
		Name:     file.Name,
		Size:     file.Size,
		Hash:     file.Hash,
		IsFolder: utils.BoolPtr(utils.DerefInt32(file.Type) == int32(native.FileType_FOLDER)),
	}
	if file.CreatedAt != nil {
		resp.CreatedAt = timestamppb.New(*file.CreatedAt)
	}
	return resp, nil
}

// AppFileTicket 为单个文件签短期票据（给"只能把凭证写进 URL"的场景）
//
// 票据沿用单文件票据实现（绑 file_id + user_id），TTL 被凭据上限收窄；
// 票据本身不携带凭据信息，所以 AuthPreviewTicketHTTP 不需要改。
func AppFileTicket(ctx context.Context, req *native.AppFileTicketReq) (*native.AppFileTicketResp, *models.Err) {
	if err := AuthorizeAppFile(ctx, req.GetFileId(), auth.AppScopeTicket); err != nil {
		return nil, err
	}
	principal, err := appPrincipalOrErr(ctx)
	if err != nil {
		return nil, err
	}
	purpose := auth.PurposePreview
	streamPath := "/api/file/stream/preview"
	if strings.EqualFold(strings.TrimSpace(req.GetPurpose()), auth.PurposeDownload) {
		purpose = auth.PurposeDownload
		streamPath = "/api/file/stream/download"
	}
	ttl := appTicketTTL(principal, req.GetTtlSeconds(), purpose)
	ticket, expireAt, signErr := auth.GetLocalAuth().SignFileTicket(req.GetFileId(), principal.UserID, purpose, ttl)
	if signErr != nil {
		return nil, &models.Err{E: signErr, C: native.RespCode_INTERNAL_ERROR}
	}
	return &native.AppFileTicketResp{
		Ticket:   strPtr(ticket),
		ExpireAt: utils.Int64Ptr(expireAt.Unix()),
		Path:     strPtr(fmt.Sprintf("%s?file_id=%s&ticket=%s", streamPath, req.GetFileId(), ticket)),
	}, nil
}

// AppFileDelete 删除文件（软删进回收站，物理清理交给回收站）
func AppFileDelete(ctx context.Context, req *native.AppFileDeleteReq) *models.Err {
	ids := req.GetIds()
	if len(ids) == 0 {
		return &models.Err{E: errors.New("ids 不能为空"), C: native.RespCode_PARAMS_ERROR}
	}
	if len(ids) > appDeleteBatchMax {
		return &models.Err{
			E: fmt.Errorf("单次最多删除 %d 个文件", appDeleteBatchMax),
			C: native.RespCode_PARAMS_ERROR,
		}
	}
	for _, id := range ids {
		if err := AuthorizeAppFile(ctx, id, auth.AppScopeDelete); err != nil {
			return err
		}
	}
	if err := DeleteFile(ctx, &native.DeleteFileReq{Ids: ids}); err != nil {
		return err
	}
	// 命名空间根被删时的自动禁用由 DeleteFile 统一处理（见 file.go）
	return nil
}

// appTicketTTL 按用途给默认 TTL，再被凭据上限收窄
func appTicketTTL(principal *auth.AppPrincipal, requested uint32, purpose string) time.Duration {
	ttl := auth.AppCredentialDefaultTicketTTL
	if purpose == auth.PurposeDownload {
		ttl = 12 * time.Hour
	}
	if requested > 0 {
		ttl = time.Duration(requested) * time.Second
	}
	if principal.MaxTicketTTL > 0 && ttl > principal.MaxTicketTTL {
		ttl = principal.MaxTicketTTL
	}
	return ttl
}

// normalAppUploadName 校验文件名：不允许路径分隔符、空名、超长
func normalAppUploadName(raw string) (string, *models.Err) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", &models.Err{E: errors.New("name 必填"), C: native.RespCode_PARAMS_ERROR}
	}
	if strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return "", &models.Err{E: errors.New("name 不能包含路径分隔符"), C: native.RespCode_PARAMS_ERROR}
	}
	if len(name) > appUploadNameMax {
		return "", &models.Err{E: errors.New("name 太长"), C: native.RespCode_PARAMS_ERROR}
	}
	return name, nil
}

// normalAppHash 校验 BLAKE3 十六进制串（与秒传口径一致：32 字节 / 64 个十六进制字符）
func normalAppHash(raw string) (string, *models.Err) {
	hash := strings.ToLower(strings.TrimSpace(raw))
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 32 {
		return "", &models.Err{
			E: errors.New("hash 必须是 BLAKE3 的 64 位十六进制串"),
			C: native.RespCode_PARAMS_ERROR,
		}
	}
	return hash, nil
}
