package server

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/server/middleware"
	"github.com/jenken827/pfm/utils"
	"google.golang.org/protobuf/encoding/protojson"
	"lukechampine.com/blake3"
)

// 应用接入的 HTTP 端到端用例：真实 mux + 真实中间件 + 真实 service + 真实 DB，
// 只把"落盘 provider"换成不存在的 provider（上传记录会异步失败，但文件记录与元数据
// 语义是真的）。它钉住的是路由装配：/api/app/** 走应用凭据、白名单之外一律 404。

// newAppRouteFixture 建 用户空间 + 命名空间根 + 一条凭据，返回 token 与目录 id
func newAppRouteFixture(t *testing.T) (token string, ownerID string, appRoot string) {
	t.Helper()
	dbtest.Setup(t)

	ownerID = uuid.New().String()
	userRoot := uuid.New().String()
	appRoot = uuid.New().String()

	for _, row := range []struct{ id, name, parent string }{
		{userRoot, "root", ""},
		{appRoot, "homekeeper", userRoot},
	} {
		if err := db.CreateFile(&entity.FileORM{
			Id:       utils.StringPtr(row.id),
			Name:     utils.StringPtr(row.name),
			ParentId: utils.StringPtr(row.parent),
			OwnerId:  utils.StringPtr(ownerID),
			Type:     utils.EnumPtr(native.FileType_FOLDER),
			IsReady:  utils.BoolPtr(true),
		}); err != nil {
			t.Fatalf("create folder %s failed: %v", row.name, err)
		}
	}
	if err := db.CreateUserSpace(&entity.UserSpaceORM{
		UserId:           utils.StringPtr(ownerID),
		RootFileId:       utils.StringPtr(userRoot),
		BoundProviderIds: utils.StringPtr("[1]"),
		QuotaBytes:       utils.Uint64Ptr(0),
		UsedBytes:        utils.Uint64Ptr(0),
	}); err != nil {
		t.Fatalf("create user space failed: %v", err)
	}

	plain, hash, err := auth.GenerateAppToken()
	if err != nil {
		t.Fatalf("generate token failed: %v", err)
	}
	if err := db.CreateAppCredential(&entity.AppCredentialORM{
		OwnerId:             utils.StringPtr(ownerID),
		ClientId:            utils.StringPtr("homekeeper"),
		Name:                utils.StringPtr("e2e"),
		TokenHash:           utils.StringPtr(hash),
		Scopes:              utils.StringPtr("read,write,delete,ticket"),
		RootFolderId:        utils.StringPtr(appRoot),
		MaxTicketTtlSeconds: utils.Uint32Ptr(600),
		Enabled:             utils.BoolPtr(true),
		DisabledReason:      utils.StringPtr(""),
	}); err != nil {
		t.Fatalf("create credential failed: %v", err)
	}
	return plain, ownerID, appRoot
}

// appTestServer 装配 /api/app/** 的真实 handler
func appTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	appMux := http.NewServeMux()
	registerAppRoutes(appMux)
	srv := httptest.NewServer(appAuthMiddleware(appMux))
	t.Cleanup(srv.Close)
	return srv
}

// postJSON 发一次带应用凭据的 POST，返回状态码与解析后的 BaseResp
func postJSON(t *testing.T, srv *httptest.Server, token, path string, body any) (*native.BaseResp, int, []byte) {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body failed: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, reader)
	if err != nil {
		t.Fatalf("new request failed: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do request failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw := readBody(t, resp)
	base := &native.BaseResp{}
	if len(raw) > 0 {
		_ = (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, base)
	}
	return base, resp.StatusCode, raw
}

// readBody 读完响应体
func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	buf := new(bytes.Buffer)
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read body failed: %v", err)
	}
	return buf.Bytes()
}

// TestAppRouteEndToEnd 走一遍 whoami → 建目录 → 上传 → stat → 票据 → 删除
func TestAppRouteEndToEnd(t *testing.T) {
	token, _, appRoot := newAppRouteFixture(t)
	srv := appTestServer(t)

	// 1. whoami：身份与命名空间必须与凭据一致
	base, status, raw := postJSON(t, srv, token, "/api/app/whoami", map[string]any{})
	if status != http.StatusOK || base.GetCode() != native.RespCode_SUCCESS {
		t.Fatalf("whoami failed: status=%d code=%v body=%s", status, base.GetCode(), raw)
	}
	who := &native.AppWhoAmIResp{}
	if err := base.GetData().UnmarshalTo(who); err != nil {
		t.Fatalf("unmarshal whoami: %v", err)
	}
	if who.GetRootFolderId() != appRoot || who.GetClientId() != "homekeeper" {
		t.Fatalf("whoami = %+v", who)
	}

	// 2. 建目录（相对命名空间根）
	base, status, raw = postJSON(t, srv, token, "/api/app/dir/ensure", map[string]any{"path": "2026/10"})
	if status != http.StatusOK || base.GetCode() != native.RespCode_SUCCESS {
		t.Fatalf("ensure dir failed: status=%d code=%v body=%s", status, base.GetCode(), raw)
	}
	dir := &native.AppEnsureDirResp{}
	if err := base.GetData().UnmarshalTo(dir); err != nil {
		t.Fatalf("unmarshal dir: %v", err)
	}
	if dir.GetFolderId() == "" {
		t.Fatal("ensure dir returned empty folder id")
	}

	// 3. 上传（content 走 base64，哈希按秒传口径算）
	content := []byte("e2e jpeg bytes")
	hasher := blake3.New(32, nil)
	_, _ = hasher.Write(content)
	base, status, raw = postJSON(t, srv, token, "/api/app/upload/small", map[string]any{
		"parentId": dir.GetFolderId(),
		"name":     "e2e.jpg",
		"size":     len(content),
		"hash":     hex.EncodeToString(hasher.Sum(nil)),
		"content":  content, // json.Marshal 对 []byte 做 base64，正好是 protojson 的期望
	})
	if status != http.StatusOK || base.GetCode() != native.RespCode_SUCCESS {
		t.Fatalf("upload failed: status=%d code=%v body=%s", status, base.GetCode(), raw)
	}
	up := &native.AppUploadSmallResp{}
	if err := base.GetData().UnmarshalTo(up); err != nil {
		t.Fatalf("unmarshal upload: %v", err)
	}
	fileID := up.GetFileId()
	if fileID == "" {
		t.Fatal("upload returned empty file id")
	}

	// 4. stat
	base, status, raw = postJSON(t, srv, token, "/api/app/file/stat", map[string]any{"fileId": fileID})
	if status != http.StatusOK || base.GetCode() != native.RespCode_SUCCESS {
		t.Fatalf("stat failed: status=%d code=%v body=%s", status, base.GetCode(), raw)
	}
	st := &native.AppFileStatResp{}
	if err := base.GetData().UnmarshalTo(st); err != nil {
		t.Fatalf("unmarshal stat: %v", err)
	}
	if st.GetSize() != uint64(len(content)) || st.GetIsFolder() {
		t.Fatalf("stat = %+v", st)
	}

	// 5. 票据：URL 里绝不能出现应用凭据
	base, status, raw = postJSON(t, srv, token, "/api/app/file/ticket", map[string]any{"fileId": fileID})
	if status != http.StatusOK || base.GetCode() != native.RespCode_SUCCESS {
		t.Fatalf("ticket failed: status=%d code=%v body=%s", status, base.GetCode(), raw)
	}
	tk := &native.AppFileTicketResp{}
	if err := base.GetData().UnmarshalTo(tk); err != nil {
		t.Fatalf("unmarshal ticket: %v", err)
	}
	if bytes.Contains([]byte(tk.GetPath()), []byte("pfm_app_")) {
		t.Fatal("ticket path must never contain the app token")
	}

	// 6. 删除（软删）
	base, status, raw = postJSON(t, srv, token, "/api/app/file/delete", map[string]any{"ids": []string{fileID}})
	if status != http.StatusOK || base.GetCode() != native.RespCode_SUCCESS {
		t.Fatalf("delete failed: status=%d code=%v body=%s", status, base.GetCode(), raw)
	}
	if _, err := db.GetFileByID(fileID); err == nil {
		t.Fatal("deleted file must not be visible in default scope")
	}
}

// TestAppRouteRejectsNonAppCredential 白名单与鉴权：JWT 进不来，未知路径也不注册
func TestAppRouteRejectsNonAppCredential(t *testing.T) {
	newAppRouteFixture(t)
	srv := appTestServer(t)

	for name, token := range map[string]string{
		"jwt":   "eyJhbGciOiJIUzI1NiJ9.eyJpZCI6IngifQ.sig",
		"mcp":   "pfm_mcp_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		"empty": "",
	} {
		base, status, raw := postJSON(t, srv, token, "/api/app/whoami", nil)
		if status != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401; body=%s", name, status, raw)
		}
		if base.GetCode() != native.RespCode_TOKEN_INVALID {
			t.Fatalf("%s: code = %v, want TOKEN_INVALID", name, base.GetCode())
		}
	}
}

// TestAppRouteManagementNotExposed 应用 mux 里不许出现管理接口（提权链的防线）
func TestAppRouteManagementNotExposed(t *testing.T) {
	token, _, _ := newAppRouteFixture(t)
	srv := appTestServer(t)

	for _, path := range []string{
		"/api/app-credential/create",
		"/api/admin/provider/list",
		"/api/mcp/token/create",
		"/api/webdav/accounts/create",
		"/api/download/offline/create",
	} {
		base, status, raw := postJSON(t, srv, token, path, map[string]any{})
		if status != http.StatusNotFound {
			t.Fatalf("%s: status = %d, want 404（不在 app mux 里）; body=%s", path, status, raw)
		}
		_ = base
	}
}

// TestAppRouteWritesAuditLog 每个 /api/app 调用都要落一条审计（异步，轮询等一会儿）
func TestAppRouteWritesAuditLog(t *testing.T) {
	token, ownerID, appRoot := newAppRouteFixture(t)
	srv := appTestServer(t)

	if _, status, raw := postJSON(t, srv, token, "/api/app/whoami", map[string]any{}); status != http.StatusOK {
		t.Fatalf("whoami failed: status=%d body=%s", status, raw)
	}

	var rows []*entity.AppAccessLogORM
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rows = nil
		if err := db.GetDB().Where("path = ? AND owner_id = ?", "/api/app/whoami", ownerID).
			Order("id DESC").Find(&rows).Error; err != nil {
			t.Fatalf("查审计失败: %v", err)
		}
		if len(rows) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(rows) == 0 {
		t.Fatal("没有写入审计行")
	}
	row := rows[0]
	if row.StatusCode == nil || *row.StatusCode != http.StatusOK {
		t.Fatalf("审计行状态码 = %+v", row.StatusCode)
	}
	if row.ClientId == nil || *row.ClientId != "homekeeper" {
		t.Fatalf("审计行 client = %+v", row.ClientId)
	}
	if row.OwnerId == nil || *row.OwnerId != ownerID {
		got := "<nil>"
		if row.OwnerId != nil {
			got = *row.OwnerId
		}
		t.Fatalf("审计 owner = %q, want %q", got, ownerID)
	}
	if row.CredentialId == nil || *row.CredentialId == 0 {
		t.Fatal("审计行缺少 credential_id")
	}
	_ = appRoot
}

// TestAppRouteRateLimited 同一凭据超频返回 429 + RATE_LIMIT_EXCEEDED，另一个凭据不受影响
func TestAppRouteRateLimited(t *testing.T) {
	token, _, _ := newAppRouteFixture(t)
	srv := appTestServer(t)

	old := appRateLimit
	appRateLimit = middleware.NewAppRateLimiter(1, time.Hour)
	t.Cleanup(func() { appRateLimit = old })

	if _, status, _ := postJSON(t, srv, token, "/api/app/whoami", map[string]any{}); status != http.StatusOK {
		t.Fatalf("首个请求应当放行，status=%d", status)
	}
	base, status, raw := postJSON(t, srv, token, "/api/app/whoami", map[string]any{})
	if status != http.StatusTooManyRequests {
		t.Fatalf("超频应当 429，status=%d body=%s", status, raw)
	}
	if base.GetCode() != native.RespCode_RATE_LIMIT_EXCEEDED {
		t.Fatalf("code = %v, want RATE_LIMIT_EXCEEDED", base.GetCode())
	}
}

// TestAppAuditRecordsFileID content 请求的 file_id 要进审计（GET + query）
func TestAppAuditRecordsFileID(t *testing.T) {
	token, ownerID, _ := newAppRouteFixture(t)
	srv := appTestServer(t)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/app/file/content?file_id=abc-123", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	var rows []*entity.AppAccessLogORM
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rows = nil
		if err := db.GetDB().Where("owner_id = ? AND path = ?", ownerID, "/api/app/file/content").
			Order("id DESC").Find(&rows).Error; err != nil {
			t.Fatalf("查审计失败: %v", err)
		}
		if len(rows) > 0 && rows[0].FileId != nil && *rows[0].FileId != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(rows) == 0 || rows[0].FileId == nil || *rows[0].FileId != "abc-123" {
		t.Fatalf("审计没记下 file_id: %+v", rows)
	}
}
