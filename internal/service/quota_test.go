package service

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/google/uuid"
	"lukechampine.com/blake3"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/utils"
)

func setTestQuota(t *testing.T, userID string, limit uint64) {
	t.Helper()
	space, err := db.GetUserSpaceByUserID(userID)
	if err != nil {
		t.Fatalf("get user space: %v", err)
	}
	space.QuotaBytes = utils.Uint64Ptr(limit)
	if err := db.UpdateUserSpace(space); err != nil {
		t.Fatalf("update user space quota: %v", err)
	}
}

func hashOfBytes(content []byte) string {
	hasher := blake3.New(32, nil)
	_, _ = hasher.Write(content)
	return hex.EncodeToString(hasher.Sum(nil))
}

func TestUploadSmallRejectsOverQuota(t *testing.T) {
	userID, _, abcID := newTestWebdavUser(t)
	setTestQuota(t, userID, 10)

	content := []byte("01234567890") // 11 字节，超过 10 字节配额
	name := "over-quota-" + uuid.New().String() + ".txt"
	_, mErr := UploadSmall(webdavTestCtx(userID), &native.UploadSmallReq{
		Name:     utils.StringPtr(name),
		Size:     utils.Uint64Ptr(uint64(len(content))),
		Hash:     utils.StringPtr(hashOfBytes(content)),
		ParentId: utils.StringPtr(abcID),
		Content:  content,
	})
	if mErr == nil {
		t.Fatal("超过配额的上传应被拒绝")
	}
	if mErr.C != native.RespCode_PARAMS_ERROR {
		t.Fatalf("配额超限错误码 = %v, want PARAMS_ERROR", mErr.C)
	}
	if !strings.Contains(mErr.E.Error(), "存储空间不足") {
		t.Fatalf("错误信息应说明配额不足，got %q", mErr.E.Error())
	}

	file, err := db.FindFileByParentAndName(abcID, name, userID)
	if err != nil {
		t.Fatalf("find file: %v", err)
	}
	if file != nil {
		t.Fatalf("配额拒绝后不应创建文件记录，got %s", *file.Id)
	}
}

func TestInitUploadRejectsOverQuota(t *testing.T) {
	userID, _, abcID := newTestWebdavUser(t)
	setTestQuota(t, userID, 10)

	content := []byte("init-over-quota-" + uuid.New().String())
	hash := hashOfBytes(content)
	_, mErr := InitUpload(webdavTestCtx(userID), &native.InitUploadReq{
		Name:     utils.StringPtr("init-" + uuid.New().String() + ".txt"),
		Size:     utils.Uint64Ptr(uint64(len(content))),
		Hash:     utils.StringPtr(hash),
		ParentId: utils.StringPtr(abcID),
	})
	if mErr == nil {
		t.Fatal("超过配额的初始化上传应被拒绝")
	}
	if mErr.C != native.RespCode_PARAMS_ERROR {
		t.Fatalf("配额超限错误码 = %v, want PARAMS_ERROR", mErr.C)
	}
	if !strings.Contains(mErr.E.Error(), "存储空间不足") {
		t.Fatalf("错误信息应说明配额不足，got %q", mErr.E.Error())
	}

	_, _, err := db.GetUploadRecordByHash(hash, true)
	if err == nil {
		t.Fatal("配额拒绝后不应创建上传任务记录")
	}
}
