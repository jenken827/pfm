package quota

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/utils"
)

func newQuotaTestOwner(t *testing.T, limit uint64) string {
	t.Helper()
	dbtest.Setup(t)

	ownerID := uuid.New().String()
	rootID := uuid.New().String()
	if err := db.CreateFile(&entity.FileORM{
		Id:       utils.StringPtr(rootID),
		Name:     utils.StringPtr("root"),
		ParentId: utils.StringPtr(""),
		OwnerId:  utils.StringPtr(ownerID),
		Type:     utils.EnumPtr(native.FileType_FOLDER),
		IsReady:  utils.BoolPtr(true),
	}); err != nil {
		t.Fatalf("create root folder: %v", err)
	}
	if err := db.CreateUserSpace(&entity.UserSpaceORM{
		UserId:           utils.StringPtr(ownerID),
		RootFileId:       utils.StringPtr(rootID),
		BoundProviderIds: utils.StringPtr("[1]"),
		QuotaBytes:       utils.Uint64Ptr(limit),
		UsedBytes:        utils.Uint64Ptr(0),
	}); err != nil {
		t.Fatalf("create user space: %v", err)
	}
	return ownerID
}

func addQuotaTestFile(t *testing.T, ownerID, name string, size uint64) string {
	t.Helper()
	id := uuid.New().String()
	if err := db.CreateFile(&entity.FileORM{
		Id:       &id,
		Name:     &name,
		ParentId: utils.StringPtr(""),
		OwnerId:  &ownerID,
		Size:     &size,
		Type:     utils.EnumPtr(native.FileType_DOCUMENT),
		IsReady:  utils.BoolPtr(true),
	}); err != nil {
		t.Fatalf("create file %s: %v", name, err)
	}
	return id
}

// 校验以实时 SUM 为准（不依赖异步 used_bytes），且覆盖新旧 size 差。
func TestCheckUsesLiveUsageAndDelta(t *testing.T) {
	ownerID := newQuotaTestOwner(t, 100)
	addQuotaTestFile(t, ownerID, "existing.bin", 60)

	// used_bytes 还是 0，但实时求和是 60；新增 40 正好到上限
	if err := Check(ownerID, 40, 0); err != nil {
		t.Fatalf("新增 40 应允许: %v", err)
	}
	if err := Check(ownerID, 41, 0); err == nil || !IsExceeded(err) {
		t.Fatalf("新增 41 应超限，got %v", err)
	}

	// 覆盖：只计算增量 100-60=40
	if err := Check(ownerID, 100, 60); err != nil {
		t.Fatalf("覆盖到 100 应允许（增量 40）: %v", err)
	}
	if err := Check(ownerID, 101, 60); err == nil || !IsExceeded(err) {
		t.Fatalf("覆盖到 101 应超限（增量 41），got %v", err)
	}

	// 缩小或等大覆盖不需要新增空间
	if err := Check(ownerID, 60, 60); err != nil {
		t.Fatalf("等大覆盖应允许: %v", err)
	}
	if err := Check(ownerID, 1, 60); err != nil {
		t.Fatalf("缩小覆盖应允许: %v", err)
	}

	// 0 = 不限制
	unlimited := newQuotaTestOwner(t, 0)
	addQuotaTestFile(t, unlimited, "large.bin", 1<<40)
	if err := Check(unlimited, 1<<40, 0); err != nil {
		t.Fatalf("无限制用户应允许任意大小: %v", err)
	}

	// 回收站里的文件按现有 used_bytes 口径仍计入
	trashOwner := newQuotaTestOwner(t, 100)
	trashFileID := addQuotaTestFile(t, trashOwner, "trash.bin", 60)
	if err := db.DeleteFiles([]string{trashFileID}); err != nil {
		t.Fatalf("soft delete file: %v", err)
	}
	if err := Check(trashOwner, 41, 0); err == nil || !IsExceeded(err) {
		t.Fatalf("回收站文件应计入用量，新增 41 应超限，got %v", err)
	}
}

func TestCheckWriteDoesNotCallWriteWhenExceeded(t *testing.T) {
	ownerID := newQuotaTestOwner(t, 10)
	addQuotaTestFile(t, ownerID, "existing.bin", 10)

	called := false
	err := CheckWrite(ownerID, 1, 0, func() error {
		called = true
		return nil
	})
	if err == nil || !IsExceeded(err) {
		t.Fatalf("应超限，got %v", err)
	}
	if called {
		t.Fatal("超限时不应执行写入回调")
	}
}

// 并发入库时，per-user 锁必须把「检查 → 写入」串行化，避免两个请求同时
// 通过检查后一起落库超卖配额。
func TestCheckWriteSerializesConcurrentWrites(t *testing.T) {
	ownerID := newQuotaTestOwner(t, 100)

	const workers = 8
	var success int32
	var mu sync.Mutex
	var unexpected []error
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			err := CheckWrite(ownerID, 60, 0, func() error {
				// 拉长写入窗口，确保没有锁时并发请求会同时通过检查。
				time.Sleep(10 * time.Millisecond)
				id := uuid.New().String()
				name := uuid.New().String()
				var size uint64 = 60
				return db.CreateFile(&entity.FileORM{
					Id:       &id,
					Name:     &name,
					ParentId: utils.StringPtr(""),
					OwnerId:  &ownerID,
					Size:     &size,
					Type:     utils.EnumPtr(native.FileType_DOCUMENT),
					IsReady:  utils.BoolPtr(true),
				})
			})
			if err == nil {
				atomic.AddInt32(&success, 1)
				return
			}
			if !IsExceeded(err) {
				mu.Lock()
				unexpected = append(unexpected, err)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()

	if len(unexpected) > 0 {
		t.Fatalf("出现非配额错误: %v", unexpected[0])
	}
	if got := atomic.LoadInt32(&success); got != 1 {
		t.Fatalf("并发只应成功 1 次，实际 %d 次", got)
	}
	used, err := db.SumAllFileSizesByOwner(ownerID)
	if err != nil {
		t.Fatalf("sum usage: %v", err)
	}
	if used != 60 {
		t.Fatalf("最终用量 = %d, want 60", used)
	}
}
