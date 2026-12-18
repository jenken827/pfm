package db_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/utils"
	"gorm.io/gorm"
)

// TestDeleteStorageProviderCleansBindings 删除 provider 时把它的 id 从
// user_spaces / files 的 bound_provider_ids 与 files.read_provider_ids 里一并剔除——
// 这些列没有外键，不清理就会留下悬空 id，展示层翻不出名字只能显示裸 id。
func TestDeleteStorageProviderCleansBindings(t *testing.T) {
	dbtest.Setup(t)

	// 合成驱动身份（测试不引用真实驱动名）
	newProvider := func(name string) uint32 {
		t.Helper()
		p := &entity.StorageProviderORM{
			DriverId: utils.StringPtr("driver_a"),
			Name:     utils.StringPtr(name),
			Config:   utils.StringPtr("{}"),
		}
		if err := db.CreateStorageProvider(p); err != nil {
			t.Fatalf("create provider %s: %v", name, err)
		}
		return *p.Id
	}

	prefix := uuid.New().String()
	doomed := newProvider("bindings-doomed-" + prefix)
	kept := newProvider("bindings-kept-" + prefix)

	// 用户空间与两个目录：一个绑定 [doomed, kept]，一个只绑定 [kept]
	userID := uuid.New().String()
	rootID := uuid.New().String()
	boundBoth := fmt.Sprintf("[%d,%d]", doomed, kept)

	root := &entity.FileORM{
		Id:               utils.StringPtr(rootID),
		Name:             utils.StringPtr(rootID),
		ParentId:         utils.StringPtr(""),
		OwnerId:          utils.StringPtr(userID),
		Type:             utils.EnumPtr(native.FileType_FOLDER),
		IsReady:          utils.BoolPtr(true),
		BoundProviderIds: utils.StringPtr(boundBoth),
		ReadProviderIds:  utils.StringPtr(boundBoth),
	}
	if err := db.CreateFile(root); err != nil {
		t.Fatalf("create root dir: %v", err)
	}

	space := &entity.UserSpaceORM{
		UserId:           utils.StringPtr(userID),
		RootFileId:       utils.StringPtr(rootID),
		BoundProviderIds: utils.StringPtr(boundBoth),
		QuotaBytes:       utils.Uint64Ptr(0),
		UsedBytes:        utils.Uint64Ptr(0),
	}
	if err := db.CreateUserSpace(space); err != nil {
		t.Fatalf("create user space: %v", err)
	}

	otherID := uuid.New().String()
	onlyKept := fmt.Sprintf("[%d]", kept)
	other := &entity.FileORM{
		Id:               utils.StringPtr(otherID),
		Name:             utils.StringPtr(otherID),
		ParentId:         utils.StringPtr(rootID),
		OwnerId:          utils.StringPtr(userID),
		Type:             utils.EnumPtr(native.FileType_FOLDER),
		IsReady:          utils.BoolPtr(true),
		BoundProviderIds: utils.StringPtr(onlyKept),
		ReadProviderIds:  utils.StringPtr(onlyKept),
	}
	if err := db.CreateFile(other); err != nil {
		t.Fatalf("create sub dir: %v", err)
	}

	if err := db.DeleteStorageProvider([]uint32{doomed}); err != nil {
		t.Fatalf("delete provider: %v", err)
	}

	if _, err := db.GetProviderByID(doomed); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("provider %d should be gone, got err=%v", doomed, err)
	}
	if _, err := db.GetProviderByID(kept); err != nil {
		t.Fatalf("provider %d should survive, got err=%v", kept, err)
	}

	want := fmt.Sprintf("[%d]", kept)
	gotSpace, err := db.GetUserSpaceByUserID(userID)
	if err != nil {
		t.Fatalf("get user space: %v", err)
	}
	if got := *gotSpace.BoundProviderIds; got != want {
		t.Fatalf("user space bindings = %s, want %s", got, want)
	}

	gotRoot, err := db.GetFileByID(rootID)
	if err != nil {
		t.Fatalf("get root dir: %v", err)
	}
	if got := *gotRoot.BoundProviderIds; got != want {
		t.Fatalf("root dir bindings = %s, want %s", got, want)
	}
	if got := *gotRoot.ReadProviderIds; got != want {
		t.Fatalf("root dir read order = %s, want %s", got, want)
	}

	// 不含被删 id 的绑定必须原样保留（不做无意义重写）
	gotOther, err := db.GetFileByID(otherID)
	if err != nil {
		t.Fatalf("get sub dir: %v", err)
	}
	if got := *gotOther.BoundProviderIds; got != onlyKept {
		t.Fatalf("untouched dir bindings = %s, want %s", got, onlyKept)
	}
	if got := *gotOther.ReadProviderIds; got != onlyKept {
		t.Fatalf("untouched dir read order = %s, want %s", got, onlyKept)
	}
}
