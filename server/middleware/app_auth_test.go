package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/globals"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/utils"
)

// 钉住 AppAuthMiddleware 的三条：只认 pfm_app_ 前缀、注入的 RootFileID 是凭据命名空间、
// IsAdmin 恒 false。第 2/3 条是"app 不能借凭据归属用户的身份扩张"的全部依据。

// appMiddlewareFixture 建目录 + 用户空间 + 凭据，返回明文令牌
func appMiddlewareFixture(t *testing.T) (token string, userID string, rootID string) {
	t.Helper()
	dbtest.Setup(t)

	userID = uuid.New().String()
	userRoot := uuid.New().String()
	rootID = uuid.New().String()

	if err := db.CreateFile(&entity.FileORM{
		Id: utils.StringPtr(userRoot), Name: utils.StringPtr("root"),
		ParentId: utils.StringPtr(""), OwnerId: utils.StringPtr(userID),
		Type: utils.EnumPtr(native.FileType_FOLDER), IsReady: utils.BoolPtr(true),
	}); err != nil {
		t.Fatalf("create user root failed: %v", err)
	}
	if err := db.CreateFile(&entity.FileORM{
		Id: utils.StringPtr(rootID), Name: utils.StringPtr("homekeeper"),
		ParentId: utils.StringPtr(userRoot), OwnerId: utils.StringPtr(userID),
		Type: utils.EnumPtr(native.FileType_FOLDER), IsReady: utils.BoolPtr(true),
	}); err != nil {
		t.Fatalf("create app root failed: %v", err)
	}
	// 用户是管理员也**不该**让 app 请求带管理员身份
	if err := db.CreateUserSpace(&entity.UserSpaceORM{
		UserId:           utils.StringPtr(userID),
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
		OwnerId:             utils.StringPtr(userID),
		ClientId:            utils.StringPtr("homekeeper"),
		Name:                utils.StringPtr("test"),
		TokenHash:           utils.StringPtr(hash),
		Scopes:              utils.StringPtr("read,write"),
		RootFolderId:        utils.StringPtr(rootID),
		MaxTicketTtlSeconds: utils.Uint32Ptr(600),
		Enabled:             utils.BoolPtr(true),
		DisabledReason:      utils.StringPtr(""),
	}); err != nil {
		t.Fatalf("create credential failed: %v", err)
	}
	return plain, userID, rootID
}

func TestAppAuthMiddlewareInjectsScopedIdentity(t *testing.T) {
	token, userID, rootID := appMiddlewareFixture(t)

	req := httptest.NewRequest("POST", "/api/app/whoami", nil)
	req.Header.Set("Authorization", "Bearer "+token)

	claims, err := AppAuthMiddleware(httptest.NewRecorder(), req)
	if err != nil {
		t.Fatalf("auth failed: %v", err)
	}
	if claims.User.Id != userID {
		t.Fatalf("claims user = %q, want %q", claims.User.Id, userID)
	}
	if claims.User.Name != "app:homekeeper" {
		t.Fatalf("claims name = %q, want app:homekeeper", claims.User.Name)
	}

	space, ok := req.Context().Value(globals.ContextUserSpaceKey).(*models.UserContext)
	if !ok || space == nil {
		t.Fatal("UserSpace must be injected (service needs provider scope)")
	}
	if space.RootFileID != rootID {
		t.Fatalf("RootFileID = %q, must be overridden to credential root %q", space.RootFileID, rootID)
	}
	if space.IsAdmin {
		t.Fatal("IsAdmin must be false for app credentials")
	}

	principal := auth.AppPrincipalFromCtx(req.Context())
	if principal == nil || principal.RootFolderID != rootID {
		t.Fatalf("principal not injected correctly: %+v", principal)
	}
}

func TestAppAuthMiddlewareRejectsOtherCredentials(t *testing.T) {
	appMiddlewareFixture(t)

	cases := map[string]string{
		"no header":    "",
		"jwt like":     "eyJhbGciOiJIUzI1NiJ9.eyJpZCI6IngifQ.sig",
		"mcp token":    "pfm_mcp_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG",
		"unknown app":  "pfm_app_does-not-exist",
		"wrong scheme": "Basic dXNlcjpwYXNz",
	}
	for name, header := range cases {
		req := httptest.NewRequest("POST", "/api/app/whoami", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		if _, err := AppAuthMiddleware(httptest.NewRecorder(), req); err == nil {
			t.Fatalf("%s: must be rejected", name)
		}
	}
}
