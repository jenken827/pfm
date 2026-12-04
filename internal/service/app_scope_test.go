package service

import (
	"context"
	"testing"
	"time"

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

// 这些用例钉住 AuthorizeAppFile 的口径：
//
//   - owner + 子树双条件，缺一不可（RootFileID 本身不是授权边界）；
//   - 越界一律报 NOT_FOUND，不向凭据持有者泄露"这个 id 存在但你无权"；
//   - scope 不足报 PERMISSION_DENIED（与"不存在"区分，便于应用侧排错）。

// appTestCtx 构造带应用凭据身份的 ctx（rootID 为命名空间根）
func appTestCtx(userID, rootID string, scopes auth.AppScopes) context.Context {
	//nolint:staticcheck // ctx key 是生产代码的字符串常量（globals.ContextUserKey），测试必须同口径注入
	ctx := context.WithValue(context.Background(), globals.ContextUserKey,
		&auth.Claims{User: auth.User{Id: userID, Name: "app:test"}})
	//nolint:staticcheck // 同上
	ctx = context.WithValue(ctx, globals.ContextUserSpaceKey, &models.UserContext{
		UserID:           userID,
		RootFileID:       rootID,
		BoundProviderIds: []uint32{1},
	})
	return auth.WithAppPrincipal(ctx, &auth.AppPrincipal{
		CredentialID: 1,
		ClientID:     "homekeeper",
		Name:         "test",
		UserID:       userID,
		Scopes:       scopes,
		RootFolderID: rootID,
		MaxTicketTTL: 10 * time.Minute,
	})
}

// appTestTree 建一棵 "userRoot/app/sub + app/../sibling" 的树
type appTestTree struct {
	userID   string
	userRoot string
	appRoot  string
	sub      string
	file     string
	sibling  string // 与 appRoot 平级，应该在命名空间之外
}

func newAppTestTree(t *testing.T) appTestTree {
	t.Helper()
	dbtest.Setup(t)

	userID := uuid.New().String()
	userRoot := createTestFolder(t, userID, "root-"+userID, "")
	if err := db.CreateUserSpace(&entity.UserSpaceORM{
		UserId:           utils.StringPtr(userID),
		RootFileId:       utils.StringPtr(userRoot),
		BoundProviderIds: utils.StringPtr("[1]"),
		QuotaBytes:       utils.Uint64Ptr(0),
		UsedBytes:        utils.Uint64Ptr(0),
	}); err != nil {
		t.Fatalf("create user space failed: %v", err)
	}
	appRoot := createTestFolder(t, userID, "homekeeper", userRoot)
	sub := createTestFolder(t, userID, "sub", appRoot)
	sibling := createTestFolder(t, userID, "photos", userRoot)
	file := createTestFolder(t, userID, "inside", appRoot)

	return appTestTree{
		userID:   userID,
		userRoot: userRoot,
		appRoot:  appRoot,
		sub:      sub,
		file:     file,
		sibling:  sibling,
	}
}

func TestAuthorizeAppFileInsideSubtree(t *testing.T) {
	tree := newAppTestTree(t)
	ctx := appTestCtx(tree.userID, tree.appRoot, auth.AppScopeRead|auth.AppScopeWrite)

	for name, id := range map[string]string{
		"app root itself": tree.appRoot,
		"direct child":    tree.file,
		"nested folder":   tree.sub,
	} {
		if err := AuthorizeAppFile(ctx, id, auth.AppScopeRead); err != nil {
			t.Fatalf("%s must be allowed: %v", name, err.E)
		}
	}
}

func TestAuthorizeAppFileOutsideSubtree(t *testing.T) {
	tree := newAppTestTree(t)
	ctx := appTestCtx(tree.userID, tree.appRoot, auth.AppScopeRead)

	// 同一用户、但在命名空间之外：必须是 NOT_FOUND（不泄露存在性），不是 PERMISSION_DENIED
	for name, id := range map[string]string{
		"user root": tree.userRoot,
		"sibling":   tree.sibling,
	} {
		err := AuthorizeAppFile(ctx, id, auth.AppScopeRead)
		if err == nil {
			t.Fatalf("%s must be denied", name)
		}
		if err.C != native.RespCode_NOT_FOUND {
			t.Fatalf("%s: code = %v, want NOT_FOUND", name, err.C)
		}
	}

	// 别人的目录（owner 不匹配）同样 NOT_FOUND
	otherUser := uuid.New().String()
	otherRoot := createTestFolder(t, otherUser, "other", "")
	err := AuthorizeAppFile(ctx, otherRoot, auth.AppScopeRead)
	if err == nil || err.C != native.RespCode_NOT_FOUND {
		t.Fatalf("other user's folder must be NOT_FOUND, got %v", err)
	}
}

func TestAuthorizeAppFileScopeDenied(t *testing.T) {
	tree := newAppTestTree(t)
	// 只给读：写操作必须 PERMISSION_DENIED（与"不存在"区分开）
	ctx := appTestCtx(tree.userID, tree.appRoot, auth.AppScopeRead)

	err := AuthorizeAppFile(ctx, tree.appRoot, auth.AppScopeWrite)
	if err == nil || err.C != native.RespCode_PERMISSION_DENIED {
		t.Fatalf("write without scope must be PERMISSION_DENIED, got %v", err)
	}
	if err := AuthorizeAppFile(ctx, tree.appRoot, auth.AppScopeDelete); err == nil {
		t.Fatal("delete without scope must be denied")
	}
}

func TestAuthorizeAppFileNoPrincipal(t *testing.T) {
	tree := newAppTestTree(t)
	// 没有 principal：绝不能因为 ctx 里有 claims 就放行
	//nolint:staticcheck // ctx key 是生产代码的字符串常量（globals.ContextUserKey）
	ctx := context.WithValue(context.Background(), globals.ContextUserKey,
		&auth.Claims{User: auth.User{Id: tree.userID, Name: tree.userID}})

	err := AuthorizeAppFile(ctx, tree.appRoot, auth.AppScopeRead)
	if err == nil || err.C != native.RespCode_TOKEN_INVALID {
		t.Fatalf("missing principal must be TOKEN_INVALID, got %v", err)
	}
}

func TestAuthorizeAppFolderRejectsFile(t *testing.T) {
	tree := newAppTestTree(t)
	ctx := appTestCtx(tree.userID, tree.appRoot, auth.AppScopeWrite)

	// 用普通文件当上传目标必须被拒（app/file 的 stat 用例里它是个"文件"占位）
	fileID := uuid.New().String()
	createTestFileRecord(t, tree.userID, tree.appRoot, fileID)

	err := AuthorizeAppFolder(ctx, fileID, auth.AppScopeWrite)
	if err == nil || err.C != native.RespCode_PARAMS_ERROR {
		t.Fatalf("upload target that is not a folder must be PARAMS_ERROR, got %v", err)
	}
}

// createTestFileRecord 建一条普通文件记录（不落盘，只用于类型判定）
func createTestFileRecord(t *testing.T, ownerID, parentID, id string) {
	t.Helper()
	err := db.CreateFile(&entity.FileORM{
		Id:       utils.StringPtr(id),
		Name:     utils.StringPtr("not-a-folder.bin"),
		ParentId: utils.StringPtr(parentID),
		OwnerId:  utils.StringPtr(ownerID),
		Type:     utils.EnumPtr(native.FileType_IMAGE),
		IsReady:  utils.BoolPtr(true),
	})
	if err != nil {
		t.Fatalf("create test file row failed: %v", err)
	}
}
