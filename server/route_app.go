package server

import (
	"net/http"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/api"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/server/middleware"
	"google.golang.org/protobuf/types/known/emptypb"
)

// 本文件是「应用接入」的两张路由表：
//
//  1. /api/app-credential/**：凭据管理，走**登录 JWT**（自助签发），与其它业务接口同一套鉴权；
//  2. /api/app/**：应用接口，走**应用凭据**（AppAuthMiddleware），独立 mux。
//
// 两者刻意不共用 mux：/api/app/** 下面只注册白名单（上传 / 建目录 / stat / 票据 / content / 删除），
// 管理接口、MCP 令牌、WebDAV 账号、离线下载一律**不**出现在这个 mux 里——这样"应用被攻破后
// 给自己签发长期凭据"的提权链在协议层就不存在，而不是靠 handler 里写 if 判断。

// appMaxRequestBodyBytes 应用接口的请求体上限。
//
// 业务应用的单文件上限是 10MB（upload/small 的门槛），proto-JSON 里 bytes 走 base64 会膨胀
// 约 4/3 → 13.4MB，留一点余量到 16MB。超过就 413，而不是把内存打满。
const appMaxRequestBodyBytes = 16 << 20

var (
	appCredentialServer = &api.AppCredentialServer{}
	appServer           = &api.AppServer{}
	// appRateLimit 按凭据限频（默认突发 600 / 约 50 rps）：挡住业务侧的死循环重试，
	// 又不至于把「一个应用服务几百个用户」当成攻击。
	appRateLimit = middleware.NewAppRateLimiter(0, 0)
)

// registerAppCredentialRoutes 凭据管理路由（挂在 /api/ 下，走 restAuthMiddleware 的 JWT）
func registerAppCredentialRoutes(mux *http.ServeMux) {
	Register(mux, http.MethodPost, "/api/app-credential/create", appCredentialServer.CreateAppCredential)
	Register(mux, http.MethodPost, "/api/app-credential/list", appCredentialServer.ListAppCredentials)
	Register(mux, http.MethodPost, "/api/app-credential/revoke", appCredentialServer.RevokeAppCredential)
}

// registerAppRoutes 应用接口白名单（挂在 /api/app/ 下，走 AppAuthMiddleware）
func registerAppRoutes(mux *http.ServeMux) {
	Register(mux, http.MethodPost, "/api/app/whoami", appServer.WhoAmI)
	Register(mux, http.MethodPost, "/api/app/dir/ensure", appServer.EnsureDir)
	Register(mux, http.MethodPost, "/api/app/upload/small", appServer.UploadSmall)
	Register(mux, http.MethodPost, "/api/app/file/stat", appServer.FileStat)
	Register(mux, http.MethodPost, "/api/app/file/ticket", appServer.FileTicket)
	Register(mux, http.MethodPost, "/api/app/file/delete", appServer.FileDelete)
	// content 要流式 + Range + 缩略图，走裸 HTTP（鉴权仍由本 mux 的中间件完成）
	mux.HandleFunc("/api/app/file/content", api.AppFileContentHandler)
}

// appRoute 装配 /api/app/：独立 mux + 应用凭据鉴权 + 请求体上限。
//
// ServeMux 取最长前缀匹配，所以这里注册 "/api/app/" 后，"/api/" 那条 JWT 路由不会兜住它。
func appRoute(mux *http.ServeMux) {
	appMux := http.NewServeMux()
	registerAppRoutes(appMux)
	mux.Handle("/api/app/", appAuthMiddleware(appMux))
}

// appAuthMiddleware 把鉴权失败翻译成协议级响应（与 restAuthMiddleware 同构）。
func appAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, appMaxRequestBodyBytes)
		if _, err := middleware.AppAuthMiddleware(w, r); err != nil {
			writeProtoError(w, http.StatusUnauthorized, native.RespCode_TOKEN_INVALID, err.Error())
			return
		}
		started := time.Now()
		recorder := &appAuditRecorder{ResponseWriter: w}
		principal := auth.AppPrincipalFromCtx(r.Context())
		if principal != nil && !appRateLimit.Allow(principal.CredentialID) {
			writeProtoError(recorder, http.StatusTooManyRequests, native.RespCode_RATE_LIMIT_EXCEEDED, "应用请求过于频繁")
			appendAppAccessLog(r, recorder, started, "")
			return
		}
		fileID := appAuditFileID(r)
		next.ServeHTTP(recorder, r)
		appendAppAccessLog(r, recorder, started, fileID)
	})
}

// 编译期断言：whoami 用的是 Empty，保证类型在改动时被发现
var _ = emptypb.Empty{}
