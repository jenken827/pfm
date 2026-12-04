package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/internal/service"
	"github.com/jenken827/pfm/internal/thumbnail"
	"github.com/jenken827/pfm/pkg/llog"
	"github.com/jenken827/pfm/server/response"
	"github.com/jenken827/pfm/utils"
	"google.golang.org/protobuf/types/known/emptypb"
)

// 应用接入（App Credential / /api/app）的处理器层。
//
// 这一层只做"取身份 → 交给 service → 包 BaseResp"，不写业务规则：
// 命名空间校验、scope、软删、秒传全在 internal/service。新增 app 接口时照此
// 加一个方法 + 在 server/route_app.go 注册一行，别在这里做授权判断。

// AppCredentialServer 应用凭据管理（JWT 自助，挂在 /api/app-credential/**）
type AppCredentialServer struct{}

// CreateAppCredential 签发凭据：明文只在这条响应里出现一次
func (s *AppCredentialServer) CreateAppCredential(ctx context.Context, req *native.CreateAppCredentialReq) (*native.BaseResp, error) {
	data, mErr := service.CreateAppCredential(ctx, req)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// ListAppCredentials 列出凭据（普通用户只看自己的）
func (s *AppCredentialServer) ListAppCredentials(ctx context.Context, req *native.ListAppCredentialsReq) (*native.BaseResp, error) {
	data, mErr := service.ListAppCredentials(ctx, req)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// RevokeAppCredential 撤销凭据（立即失效）
func (s *AppCredentialServer) RevokeAppCredential(ctx context.Context, req *native.RevokeAppCredentialReq) (*native.BaseResp, error) {
	if mErr := service.RevokeAppCredential(ctx, req); mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(nil)
}

// AppServer 应用接入接口（凭据鉴权，挂在 /api/app/**）
type AppServer struct{}

// WhoAmI 凭据自检（SDK 握手 / 排障）
func (s *AppServer) WhoAmI(ctx context.Context, _ *emptypb.Empty) (*native.BaseResp, error) {
	data, mErr := service.AppWhoAmI(ctx)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// EnsureDir 按相对路径确保目录存在（mkdir -p）
func (s *AppServer) EnsureDir(ctx context.Context, req *native.AppEnsureDirReq) (*native.BaseResp, error) {
	data, mErr := service.AppEnsureDir(ctx, req)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// UploadSmall 小文件上传（≤10MB，BLAKE3 秒传）
func (s *AppServer) UploadSmall(ctx context.Context, req *native.AppUploadSmallReq) (*native.BaseResp, error) {
	data, mErr := service.AppUploadSmall(ctx, req)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// FileStat 查文件元信息
func (s *AppServer) FileStat(ctx context.Context, req *native.AppFileStatReq) (*native.BaseResp, error) {
	data, mErr := service.AppFileStat(ctx, req)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// FileTicket 为单个文件签短期票据
func (s *AppServer) FileTicket(ctx context.Context, req *native.AppFileTicketReq) (*native.BaseResp, error) {
	data, mErr := service.AppFileTicket(ctx, req)
	if mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(data)
}

// FileDelete 删除文件（软删进回收站）
func (s *AppServer) FileDelete(ctx context.Context, req *native.AppFileDeleteReq) (*native.BaseResp, error) {
	if mErr := service.AppFileDelete(ctx, req); mErr != nil {
		return response.ErrResp(mErr)
	}
	return response.SuccessResp(nil)
}

// AppFileContentHandler 取文件字节（GET /api/app/file/content）。
//
// 裸 HTTP：要流式 + Range + 缩略图，不走统一分发器。鉴权由 AppAuthMiddleware 完成，
// 这里再做一次**命名空间校验**（中间件只证明"你是谁"，不证明"这个 file_id 归你"）。
//
// 默认返回缩略图（列表用），`original=true` 才给原图；`thumb=large` 取大图档。
// 响应带 ETag（内容 hash），代理模式下业务应用可据此做 304 与本地缓存。
func AppFileContentHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fileID := strings.TrimSpace(r.URL.Query().Get("file_id"))
	if fileID == "" {
		http.Error(w, "file_id is required", http.StatusBadRequest)
		return
	}
	if mErr := service.AuthorizeAppFile(ctx, fileID, auth.AppScopeRead); mErr != nil {
		writeAppError(w, mErr)
		return
	}

	skipThumb := r.URL.Query().Get("original") == "true"
	if !skipThumb {
		size := thumbnail.SmallSize()
		if strings.EqualFold(r.URL.Query().Get("thumb"), "large") {
			size = thumbnail.LargeSize()
		}
		if serveThumbnail(w, r, fileID, size) {
			return
		}
	}

	// ETag 用内容 hash：同一份字节在换名 / 换目录后仍然命中，代理侧缓存更稳
	if file, err := db.GetFileByID(fileID); err == nil && file != nil {
		if hash := utils.DerefString(file.Hash); hash != "" {
			etag := `"` + hash + `"`
			w.Header().Set("ETag", etag)
			if match := r.Header.Get("If-None-Match"); match != "" && match == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}

	result, err := service.GetFileStream(ctx, fileID, nil)
	if err != nil {
		llog.L().Errorf("app file content failed, file_id: %s, err: %v", fileID, err)
		http.Error(w, err.Error(), httpStatusFromError(err))
		return
	}
	utils.Go(func() { service.UpdateFileAccess(fileID) })

	// 与三个流式 handler 一致：预下载中时 Reader 是 nil，漏判会 panic
	if result.IsPreDownload {
		respondPreDownload(w, result.PreDownloadData)
		return
	}
	defer func() { _ = result.Reader.Close() }()

	// 带凭证的响应不进共享缓存：业务应用自己做服务端缓存，浏览器只按 private 存
	w.Header().Set("Cache-Control", "private, max-age=3600")
	streamResponse(w, r, result, "inline")
}

// writeAppError 把 service 的业务错误映射成 HTTP 状态码（app 接口不走 BaseResp 包装）
func writeAppError(w http.ResponseWriter, err *models.Err) {
	status := http.StatusBadRequest
	switch err.C {
	case native.RespCode_TOKEN_INVALID:
		status = http.StatusUnauthorized
	case native.RespCode_PERMISSION_DENIED:
		status = http.StatusForbidden
	case native.RespCode_NOT_FOUND:
		status = http.StatusNotFound
	case native.RespCode_INTERNAL_ERROR, native.RespCode_DB_ERROR:
		status = http.StatusInternalServerError
	}
	http.Error(w, err.E.Error(), status)
}
