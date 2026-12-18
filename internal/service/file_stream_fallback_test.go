package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-plugin-sdk/driver/types"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/globals"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/internal/storage"
	"github.com/jenken827/pfm/utils"
)

// fallbackTestDriver 只实现 StorageDriver 的 Open：按配置返回内容或错误，并记录尝试次数。
type fallbackTestDriver struct {
	order   uint32
	content string
	openErr error
	calls   int
}

func (d *fallbackTestDriver) GetType() string { return "fallback-test" }
func (d *fallbackTestDriver) GetName() string { return "fallback-test" }
func (d *fallbackTestDriver) GetConfig() any  { return nil }
func (d *fallbackTestDriver) GetProviderConfig() *types.ProviderConfig {
	return &types.ProviderConfig{SortOrder: d.order}
}
func (d *fallbackTestDriver) Upload(context.Context, types.UploadSource, types.UploadOptions) ([]types.FileRef, error) {
	return nil, errors.New("not implemented")
}
func (d *fallbackTestDriver) Open(context.Context, []types.FileRef, types.OpenOptions) (types.ReadSeekCloser, error) {
	d.calls++
	if d.openErr != nil {
		return nil, d.openErr
	}
	return &fallbackReadSeekCloser{Reader: strings.NewReader(d.content)}, nil
}

type fallbackReadSeekCloser struct {
	*strings.Reader
}

func (fallbackReadSeekCloser) Close() error { return nil }

func storeFallbackDriver(t *testing.T, id uint32, d *fallbackTestDriver) {
	t.Helper()
	storage.GetStorages().Store(id, d)
	t.Cleanup(func() { storage.GetStorages().Delete(id) })
}

// setupFallbackUser 建 UserSpace（分配集 + ctx）与根目录，返回 (userID, rootID, ctx)。
func setupFallbackUser(t *testing.T, assigned ...uint32) (string, string, context.Context) {
	t.Helper()
	dbtest.Setup(t)

	userID := uuid.New().String()
	rootID := createTestFolder(t, userID, "root-"+userID, "")
	space := &entity.UserSpaceORM{
		UserId:           utils.StringPtr(userID),
		RootFileId:       utils.StringPtr(rootID),
		BoundProviderIds: utils.StringPtr(storage.EncodeProviderIds(assigned)),
		QuotaBytes:       utils.Uint64Ptr(0),
		UsedBytes:        utils.Uint64Ptr(0),
	}
	if err := db.CreateUserSpace(space); err != nil {
		t.Fatalf("create user space: %v", err)
	}

	ctx := context.WithValue(context.Background(), globals.ContextUserKey,
		&auth.Claims{User: auth.User{Id: userID, Name: userID}})
	ctx = context.WithValue(ctx, globals.ContextUserSpaceKey, &models.UserContext{
		UserID:           userID,
		RootFileID:       rootID,
		BoundProviderIds: assigned,
	})
	return userID, rootID, ctx
}

func setFolderReadOrder(t *testing.T, folderID, raw string) {
	t.Helper()
	if err := db.UpdateDir(&entity.FileORM{
		Id:              utils.StringPtr(folderID),
		ReadProviderIds: utils.StringPtr(raw),
	}); err != nil {
		t.Fatalf("set folder read order: %v", err)
	}
}

func createFallbackFile(t *testing.T, ownerID, parentID, hash string) string {
	t.Helper()
	fileID := uuid.New().String()
	if err := db.CreateFile(&entity.FileORM{
		Id:       utils.StringPtr(fileID),
		Name:     utils.StringPtr("fallback.txt"),
		ParentId: utils.StringPtr(parentID),
		OwnerId:  utils.StringPtr(ownerID),
		Type:     utils.EnumPtr(native.FileType_DOCUMENT),
		Size:     utils.Uint64Ptr(5),
		Hash:     utils.StringPtr(hash),
		Mime:     utils.StringPtr("text/plain"),
		IsReady:  utils.BoolPtr(true),
	}); err != nil {
		t.Fatalf("create fallback file: %v", err)
	}
	return fileID
}

func addFallbackLocation(t *testing.T, hash string, providerID uint32) {
	t.Helper()
	if err := db.CreateFileLocation(&entity.FileLocationORM{
		Blake3Hash:  utils.StringPtr(hash),
		ProviderId:  utils.Uint32Ptr(providerID),
		Path:        utils.StringPtr(fmt.Sprintf("/fallback/%s/%d", hash, providerID)),
		Status:      utils.Int32Ptr(int32(native.LocationStatus_PCOMPLETED)),
		ChunkNumber: utils.Uint32Ptr(0),
		ChunkTotal:  utils.Uint32Ptr(1),
		Size:        utils.Uint64Ptr(5),
		Encrypted:   utils.BoolPtr(false),
	}); err != nil {
		t.Fatalf("create fallback location: %v", err)
	}
}

func readStreamBody(t *testing.T, ctx context.Context, fileID string) string {
	t.Helper()
	result, err := GetFileStream(ctx, fileID, nil)
	if err != nil {
		t.Fatalf("GetFileStream failed: %v", err)
	}
	defer result.Reader.Close()
	body, err := io.ReadAll(result.Reader)
	if err != nil {
		t.Fatalf("read stream body: %v", err)
	}
	return string(body)
}

// TestGetFileStreamFallsBackAcrossProviders 验证：
//   - 目录 read_provider_ids 优先于全局 sort_order（即使全局优先级更高的是别的 provider）；
//   - 前缀 provider 打开失败会自动切换到下一个候选（未列出的完整副本按全局顺序兜底）；
//   - 目录未配置时按全局 sort_order 选源，也会在打开失败时切换；
//   - 失败切换只发生在允许集内，绝不因为失败改去别人的 provider。
func TestGetFileStreamFallsBackAcrossProviders(t *testing.T) {
	t.Run("directory prefix first then unlisted fallback", func(t *testing.T) {
		const (
			pA uint32 = 9211
			pB uint32 = 9212
		)
		driverA := &fallbackTestDriver{order: 2, openErr: errors.New("A read failed")}
		driverB := &fallbackTestDriver{order: 1, content: "content-B"}
		storeFallbackDriver(t, pA, driverA)
		storeFallbackDriver(t, pB, driverB)

		userID, rootID, ctx := setupFallbackUser(t, pA, pB)
		folderID := createTestFolder(t, userID, "custom-order", rootID)
		// 只列出 A：全局优先级 B 更高，但目录明确要先试 A；A 失败后仍会尝试 B。
		setFolderReadOrder(t, folderID, fmt.Sprintf("[%d]", pA))
		hash := strings.ReplaceAll(uuid.New().String(), "-", "")
		fileID := createFallbackFile(t, userID, folderID, hash)
		addFallbackLocation(t, hash, pA)
		addFallbackLocation(t, hash, pB)

		if got := readStreamBody(t, ctx, fileID); got != "content-B" {
			t.Fatalf("body = %q, want content-B", got)
		}
		if driverA.calls != 1 || driverB.calls != 1 {
			t.Fatalf("calls A=%d B=%d, want both 1 (A first then B fallback)", driverA.calls, driverB.calls)
		}
	})

	t.Run("inherits ancestor read order", func(t *testing.T) {
		const (
			pA uint32 = 9221
			pB uint32 = 9222
		)
		driverA := &fallbackTestDriver{order: 2, openErr: errors.New("A read failed")}
		driverB := &fallbackTestDriver{order: 1, content: "content-B"}
		storeFallbackDriver(t, pA, driverA)
		storeFallbackDriver(t, pB, driverB)

		userID, rootID, ctx := setupFallbackUser(t, pA, pB)
		parentID := createTestFolder(t, userID, "parent", rootID)
		setFolderReadOrder(t, parentID, fmt.Sprintf("[%d]", pA))
		childID := createTestFolder(t, userID, "child", parentID) // 自身未设置，向上继承
		hash := strings.ReplaceAll(uuid.New().String(), "-", "")
		fileID := createFallbackFile(t, userID, childID, hash)
		addFallbackLocation(t, hash, pA)
		addFallbackLocation(t, hash, pB)

		if got := readStreamBody(t, ctx, fileID); got != "content-B" {
			t.Fatalf("body = %q, want content-B", got)
		}
		if driverA.calls != 1 || driverB.calls != 1 {
			t.Fatalf("calls A=%d B=%d, want ancestor order A first then B fallback", driverA.calls, driverB.calls)
		}
	})

	t.Run("global sort order fallback without folder setting", func(t *testing.T) {
		const (
			pA uint32 = 9231
			pB uint32 = 9232
		)
		driverA := &fallbackTestDriver{order: 1, openErr: errors.New("A read failed")}
		driverB := &fallbackTestDriver{order: 2, content: "content-B"}
		storeFallbackDriver(t, pA, driverA)
		storeFallbackDriver(t, pB, driverB)

		userID, rootID, ctx := setupFallbackUser(t, pA, pB)
		hash := strings.ReplaceAll(uuid.New().String(), "-", "")
		fileID := createFallbackFile(t, userID, rootID, hash)
		addFallbackLocation(t, hash, pA)
		addFallbackLocation(t, hash, pB)

		if got := readStreamBody(t, ctx, fileID); got != "content-B" {
			t.Fatalf("body = %q, want content-B", got)
		}
		if driverA.calls != 1 || driverB.calls != 1 {
			t.Fatalf("calls A=%d B=%d, want A then B under global order", driverA.calls, driverB.calls)
		}
	})

	t.Run("never attempts provider outside user scope on failure", func(t *testing.T) {
		const (
			pMine  uint32 = 9241
			pOther uint32 = 9242
		)
		driverMine := &fallbackTestDriver{order: 1, openErr: errors.New("mine read failed")}
		driverOther := &fallbackTestDriver{order: 0, content: "other-user-copy"}
		storeFallbackDriver(t, pMine, driverMine)
		storeFallbackDriver(t, pOther, driverOther)

		userID, rootID, ctx := setupFallbackUser(t, pMine)
		hash := strings.ReplaceAll(uuid.New().String(), "-", "")
		fileID := createFallbackFile(t, userID, rootID, hash)
		addFallbackLocation(t, hash, pMine)
		addFallbackLocation(t, hash, pOther)

		if _, err := GetFileStream(ctx, fileID, nil); err == nil {
			t.Fatal("expected error when all in-scope providers fail")
		}
		if driverMine.calls != 1 {
			t.Fatalf("in-scope provider calls = %d, want 1", driverMine.calls)
		}
		if driverOther.calls != 0 {
			t.Fatalf("out-of-scope provider was tried %d times, must stay 0", driverOther.calls)
		}
	})
}

// TestDirReadProviderOrderCreateUpdate 验证目录读取顺序的持久化口径：
// 创建时继承父目录 / 显式覆盖；更新时显式替换、clear 清空且与列表互斥；
// 越界 provider 必须被拒绝。
func TestDirReadProviderOrderCreateUpdate(t *testing.T) {
	dbtest.Setup(t)
	userID, rootID, ctx := setupFallbackUser(t, 9311, 9312)

	for _, id := range []uint32{9311, 9312} {
		p := &entity.StorageProviderORM{
			Id:       utils.Uint32Ptr(id),
			Name:     utils.StringPtr(fmt.Sprintf("dir-order-%d", id)),
			DriverId: utils.StringPtr("local"),
			Config:   utils.StringPtr("{}"),
			Enabled:  utils.BoolPtr(true),
		}
		if err := db.CreateStorageProvider(p); err != nil {
			t.Fatalf("create provider %d: %v", id, err)
		}
	}

	parentID := createTestFolder(t, userID, "parent", rootID)
	if mErr := UpdateDir(ctx, &native.UpdateDirReq{
		Id:              utils.StringPtr(parentID),
		ReadProviderIds: []uint32{9312, 9311},
	}); mErr != nil {
		t.Fatalf("update parent read order: %v", mErr.E)
	}
	parent, err := db.GetFileByID(parentID)
	if err != nil || parent.ReadProviderIds == nil || *parent.ReadProviderIds != "[9312,9311]" {
		t.Fatalf("parent read order = %v, err=%v", parent, err)
	}

	// 不传 read_provider_ids → 继承父目录当前顺序
	inheritedID, mErr := CreateDir(ctx, &native.CreateDirReq{
		Name:     utils.StringPtr("inherited"),
		ParentId: utils.StringPtr(parentID),
	})
	if mErr != nil {
		t.Fatalf("create inherited dir: %v", mErr.E)
	}
	inherited, err := db.GetFileByID(inheritedID)
	if err != nil || inherited.ReadProviderIds == nil || *inherited.ReadProviderIds != "[9312,9311]" {
		t.Fatalf("inherited read order = %v, err=%v", inherited, err)
	}

	// 显式传入 → 覆盖父目录顺序
	overrideID, mErr := CreateDir(ctx, &native.CreateDirReq{
		Name:            utils.StringPtr("override"),
		ParentId:        utils.StringPtr(parentID),
		ReadProviderIds: []uint32{9311},
	})
	if mErr != nil {
		t.Fatalf("create override dir: %v", mErr.E)
	}
	override, err := db.GetFileByID(overrideID)
	if err != nil || override.ReadProviderIds == nil || *override.ReadProviderIds != "[9311]" {
		t.Fatalf("override read order = %v, err=%v", override, err)
	}

	// clear_read_provider_ids → 清空为 '[]'（读取时恢复继承父目录）
	if mErr := UpdateDir(ctx, &native.UpdateDirReq{
		Id:                   utils.StringPtr(overrideID),
		ClearReadProviderIds: utils.BoolPtr(true),
	}); mErr != nil {
		t.Fatalf("clear read order: %v", mErr.E)
	}
	cleared, err := db.GetFileByID(overrideID)
	if err != nil || cleared.ReadProviderIds == nil || *cleared.ReadProviderIds != "[]" {
		t.Fatalf("cleared read order = %v, err=%v", cleared, err)
	}

	// clear 与列表互斥
	mErr = UpdateDir(ctx, &native.UpdateDirReq{
		Id:                   utils.StringPtr(overrideID),
		ReadProviderIds:      []uint32{9311},
		ClearReadProviderIds: utils.BoolPtr(true),
	})
	if mErr == nil || mErr.C != native.RespCode_PARAMS_ERROR {
		t.Fatalf("clear + ids should fail PARAMS_ERROR, got %+v", mErr)
	}

	// 不在管理员分配集内的 provider 拒绝
	mErr = UpdateDir(ctx, &native.UpdateDirReq{
		Id:              utils.StringPtr(overrideID),
		ReadProviderIds: []uint32{9313},
	})
	if mErr == nil || mErr.C != native.RespCode_PERMISSION_DENIED {
		t.Fatalf("out-of-scope read order should fail PERMISSION_DENIED, got %+v", mErr)
	}
}
