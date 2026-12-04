package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/pkg/llog"
	"github.com/jenken827/pfm/utils"
)

// appAuditRecorder 旁路记录状态码与响应字节数，不影响原 ResponseWriter 的行为
type appAuditRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (a *appAuditRecorder) WriteHeader(code int) {
	if a.status == 0 {
		a.status = code
	}
	a.ResponseWriter.WriteHeader(code)
}

func (a *appAuditRecorder) Write(b []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	n, err := a.ResponseWriter.Write(b)
	a.bytes += int64(n)
	return n, err
}

// Flush 保留流式能力（content 接口是 io.Copy 直出，不能因包装而失去 flush）
func (a *appAuditRecorder) Flush() {
	if f, ok := a.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// appAuditMaxBody 审计解析 file_id 时允许缓冲的请求体上限（upload 接口直接跳过）
const appAuditMaxBody = 64 << 10

// appAuditFileID 从请求里取目标文件 id（只读不消费：小请求体会被原样放回）
//
// 大 body 的接口（upload/small 的 base64 内容）不缓冲，避免为了审计多拷一份内存。
func appAuditFileID(r *http.Request) string {
	if v := strings.TrimSpace(r.URL.Query().Get("file_id")); v != "" {
		return v
	}
	if r.Method != http.MethodPost || r.Body == nil || r.URL.Path == "/api/app/upload/small" {
		return ""
	}
	if r.ContentLength < 0 || r.ContentLength > appAuditMaxBody {
		return ""
	}
	raw, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) == 0 {
		return ""
	}
	var payload struct {
		FileID      string   `json:"fileId"`
		FileIDSnake string   `json:"file_id"`
		IDs         []string `json:"ids"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	switch {
	case payload.FileID != "":
		return payload.FileID
	case payload.FileIDSnake != "":
		return payload.FileIDSnake
	case len(payload.IDs) == 1:
		return payload.IDs[0]
	}
	return ""
}

// appAuditSem 限制并发写审计的 goroutine 数：审计写不进来时宁可丢记录，也别拖垮请求
var appAuditSem = make(chan struct{}, 16)

// appendAppAccessLog 异步落一条审计（失败只打日志，不影响响应）
func appendAppAccessLog(r *http.Request, recorder *appAuditRecorder, started time.Time, fileID string) {
	principal := auth.AppPrincipalFromCtx(r.Context())
	if principal == nil {
		return
	}
	status := recorder.status
	if status == 0 {
		status = http.StatusOK
	}
	row := &entity.AppAccessLogORM{
		CredentialId: utils.Uint32Ptr(principal.CredentialID),
		OwnerId:      utils.StringPtr(principal.UserID),
		ClientId:     utils.StringPtr(principal.ClientID),
		Method:       utils.StringPtr(r.Method),
		Path:         utils.StringPtr(r.URL.Path),
		FileId:       utils.StringPtr(fileID),
		StatusCode:   utils.Int32Ptr(int32(status)),
		Bytes:        utils.Int64Ptr(recorder.bytes),
		DurationMs:   utils.Int64Ptr(time.Since(started).Milliseconds()),
		RemoteAddr:   utils.StringPtr(remoteHost(r)),
	}
	select {
	case appAuditSem <- struct{}{}:
		go func() {
			defer func() { <-appAuditSem }()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := db.CreateAppAccessLogContext(ctx, row); err != nil {
				llog.L().Warnf("写应用审计失败: path=%s err=%v", r.URL.Path, err)
			}
		}()
	default:
		llog.L().Warnf("审计队列已满，丢弃一条: path=%s", r.URL.Path)
	}
}

// remoteHost 只留 IP（端口没有审计价值，也少一行变化位）
func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
