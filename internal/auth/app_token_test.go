package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/utils"
)

// 这些用例钉住三件事：令牌格式与哈希口径、scope 解析、以及
// VerifyAppToken 的失败分类（无效/撤销/过期/禁用/根目录失效）——后者是
// "凭据失效时用户能不能看懂原因"的全部依据。

func TestGenerateAppToken(t *testing.T) {
	plain, hash, err := GenerateAppToken()
	if err != nil {
		t.Fatalf("generate failed: %v", err)
	}
	if !strings.HasPrefix(plain, AppTokenPrefix) {
		t.Fatalf("token %q must start with %q", plain, AppTokenPrefix)
	}
	if len(hash) != 64 {
		t.Fatalf("hash length = %d, want 64", len(hash))
	}
	if hash != HashAppToken(plain) {
		t.Fatal("returned hash must equal HashAppToken(plain)")
	}

	other, _, err := GenerateAppToken()
	if err != nil {
		t.Fatalf("generate second failed: %v", err)
	}
	if other == plain {
		t.Fatal("two generated tokens must differ")
	}
}

func TestAppScopesParseAndString(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"read", "read"},
		{"ticket,read", "read,ticket"},
		{" read , write , delete , ticket ", "read,write,delete,ticket"},
	}
	for _, c := range cases {
		scopes, err := ParseAppScopes(c.in)
		if err != nil {
			t.Fatalf("parse %q failed: %v", c.in, err)
		}
		if got := scopes.String(); got != c.want {
			t.Fatalf("parse %q -> %q, want %q", c.in, got, c.want)
		}
	}

	if _, err := ParseAppScopes("read,admin"); err == nil {
		t.Fatal("unknown scope must be rejected, not silently ignored")
	}

	scopes, _ := ParseAppScopes("read,write")
	if !scopes.Has(AppScopeRead) || !scopes.Has(AppScopeWrite) {
		t.Fatal("read+write must include both bits")
	}
	if scopes.Has(AppScopeDelete) {
		t.Fatal("read+write must not include delete")
	}
	if !scopes.Has(AppScopeRead | AppScopeWrite) {
		t.Fatal("Has with combined bits must require all of them")
	}
}

// appTokenFixture 建一个用户目录 + 一条凭据，返回明文
func appTokenFixture(t *testing.T, scopes string) (plain string, ownerID string, rootID string, credID uint32) {
	t.Helper()
	dbtest.Setup(t)

	ownerID = uuid.New().String()
	rootID = uuid.New().String()
	if err := db.CreateFile(&entity.FileORM{
		Id:       utils.StringPtr(rootID),
		Name:     utils.StringPtr("app-root"),
		ParentId: utils.StringPtr(""),
		OwnerId:  utils.StringPtr(ownerID),
		Type:     utils.EnumPtr(native.FileType_FOLDER),
		IsReady:  utils.BoolPtr(true),
	}); err != nil {
		t.Fatalf("create root folder failed: %v", err)
	}

	plain, hash, err := GenerateAppToken()
	if err != nil {
		t.Fatalf("generate token failed: %v", err)
	}
	row := &entity.AppCredentialORM{
		OwnerId:             utils.StringPtr(ownerID),
		ClientId:            utils.StringPtr("homekeeper"),
		Name:                utils.StringPtr("test"),
		TokenHash:           utils.StringPtr(hash),
		Scopes:              utils.StringPtr(scopes),
		RootFolderId:        utils.StringPtr(rootID),
		MaxTicketTtlSeconds: utils.Uint32Ptr(600),
		Enabled:             utils.BoolPtr(true),
		DisabledReason:      utils.StringPtr(""),
	}
	if err := db.CreateAppCredential(row); err != nil {
		t.Fatalf("create credential failed: %v", err)
	}
	return plain, ownerID, rootID, utils.DerefUint32(row.Id)
}

func TestVerifyAppTokenOK(t *testing.T) {
	plain, ownerID, rootID, credID := appTokenFixture(t, "read,write,ticket")

	principal, err := VerifyAppToken(plain)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if principal.CredentialID != credID {
		t.Fatalf("credential id = %d, want %d", principal.CredentialID, credID)
	}
	if principal.UserID != ownerID || principal.RootFolderID != rootID {
		t.Fatalf("principal = %+v, want owner=%s root=%s", principal, ownerID, rootID)
	}
	if principal.ClientID != "homekeeper" {
		t.Fatalf("client id = %q", principal.ClientID)
	}
	if !principal.Scopes.Has(AppScopeRead | AppScopeWrite | AppScopeTicket) {
		t.Fatalf("scopes = %v", principal.Scopes)
	}
	if principal.MaxTicketTTL != 10*time.Minute {
		t.Fatalf("max ticket ttl = %v, want 10m", principal.MaxTicketTTL)
	}
}

func TestVerifyAppTokenRejections(t *testing.T) {
	plain, _, _, credID := appTokenFixture(t, "read")

	if _, err := VerifyAppToken("pfm_mcp_whatever"); !errors.Is(err, ErrAppTokenInvalid) {
		t.Fatalf("wrong prefix: err = %v, want ErrAppTokenInvalid", err)
	}
	if _, err := VerifyAppToken("pfm_app_does-not-exist"); !errors.Is(err, ErrAppTokenNotFound) {
		t.Fatalf("unknown token: err = %v, want ErrAppTokenNotFound", err)
	}
	if _, err := VerifyAppToken(""); !errors.Is(err, ErrAppTokenInvalid) {
		t.Fatalf("empty token: err = %v, want ErrAppTokenInvalid", err)
	}

	// 手动禁用
	if err := db.DisableAppCredential(credID, "测试禁用"); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if _, err := VerifyAppToken(plain); !errors.Is(err, ErrAppCredentialDisabled) {
		t.Fatalf("disabled: err = %v, want ErrAppCredentialDisabled", err)
	}
}

func TestVerifyAppTokenExpired(t *testing.T) {
	plain, _, _, credID := appTokenFixture(t, "read")

	past := time.Now().Add(-time.Hour)
	if err := db.GetDB().Model(&entity.AppCredentialORM{}).
		Where("id = ?", credID).
		Update("expires_at", past).Error; err != nil {
		t.Fatalf("update expires_at failed: %v", err)
	}
	if _, err := VerifyAppToken(plain); !errors.Is(err, ErrAppTokenExpired) {
		t.Fatalf("expired: err = %v, want ErrAppTokenExpired", err)
	}
}

func TestVerifyAppTokenRootGoneAutoDisables(t *testing.T) {
	plain, _, rootID, credID := appTokenFixture(t, "read")

	// 根目录被物理删除（模拟绕过 service 的删除，例如手工清库）
	if err := db.GetDB().Where("id = ?", rootID).Delete(&entity.FileORM{}).Error; err != nil {
		t.Fatalf("delete root failed: %v", err)
	}

	if _, err := VerifyAppToken(plain); !errors.Is(err, ErrAppCredentialRootInvalid) {
		t.Fatalf("root gone: err = %v, want ErrAppCredentialRootInvalid", err)
	}
	row, err := db.GetAppCredentialByID(credID)
	if err != nil {
		t.Fatalf("reload credential failed: %v", err)
	}
	if utils.DerefBool(row.Enabled) {
		t.Fatal("credential must be auto-disabled after root folder disappears")
	}
	if utils.DerefString(row.DisabledReason) == "" {
		t.Fatal("auto-disable must record a reason for the UI")
	}
}
