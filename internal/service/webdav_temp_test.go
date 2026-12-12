package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/utils"
)

// 暂存目录按内容寻址（TempDir/<hash>/），同一份内容并发上传时多个记录共用一个
// 目录。清理 webdav 上传的暂存必须只删自己的那个文件，不能把目录里别人的分发源
// 一起删掉——否则另一条上传必然 "source file not found"，且失败后没有暂存可重试。
func TestRemoveWebdavTempKeepsSiblingStaging(t *testing.T) {
	dbtest.Setup(t)

	dir := filepath.Join(t.TempDir(), "hash")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mine := filepath.Join(dir, "a.jpg")
	sibling := filepath.Join(dir, "b.jpg")
	for _, p := range []string{mine, sibling} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	removeWebdavTemp(mine)

	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Fatalf("自己的暂存文件应被删除, stat err = %v", err)
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatalf("同目录下别人的暂存必须保留: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("目录里还有文件时不能删目录: %v", err)
	}
}

// 有活跃上传记录仍然指着这个暂存文件时（同 hash 同名并发上传），连自己的文件
// 也不能删，否则会把那次上传的分发源一起带走。
func TestRemoveWebdavTempKeepsActiveRecordStaging(t *testing.T) {
	dbtest.Setup(t)

	tempPath := filepath.Join(t.TempDir(), "hash", "c.jpg")
	if err := os.MkdirAll(filepath.Dir(tempPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(tempPath, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	hash := "webdavtemp-test-hash-" + t.Name()
	rec := &entity.UploadRecordORM{
		FileName:          utils.StringPtr("c.jpg"),
		FileSize:          utils.Uint64Ptr(1),
		ParentId:          utils.StringPtr("root"),
		FileHash:          &hash,
		TempPath:          &tempPath,
		TargetProviderIds: utils.StringPtr("[]"),
		Status:            utils.EnumPtr(native.LocationStatus_PPENDING),
		TaskStatus:        utils.EnumPtr(native.UploadStatus_PENDING),
		TaskType:          utils.EnumPtr(native.UploadTaskType_UPLOAD),
		OwnerId:           utils.StringPtr("owner-" + t.Name()),
	}
	if err := db.GetDB().Create(rec).Error; err != nil {
		t.Fatalf("create upload record: %v", err)
	}

	removeWebdavTemp(tempPath)

	if _, err := os.Stat(tempPath); err != nil {
		t.Fatalf("活跃上传还在用这个暂存文件时不能删: %v", err)
	}
}

// HasActiveUploadTaskByHash 只认真实上传任务：SYNC 记录不会产出完整源，
// 用它判断「值不值得等源」会永远为真。
func TestHasActiveUploadTaskByHash(t *testing.T) {
	dbtest.Setup(t)

	hash := "active-upload-task-hash-" + t.Name()
	if db.HasActiveUploadTaskByHash(hash) {
		t.Fatal("没有记录时应为 false")
	}

	syncRec := &entity.UploadRecordORM{
		FileName:          utils.StringPtr("s.jpg"),
		FileSize:          utils.Uint64Ptr(1),
		ParentId:          utils.StringPtr("root"),
		FileHash:          &hash,
		TempPath:          utils.StringPtr(""),
		TargetProviderIds: utils.StringPtr("[]"),
		Status:            utils.EnumPtr(native.LocationStatus_PPENDING),
		TaskStatus:        utils.EnumPtr(native.UploadStatus_PENDING),
		TaskType:          utils.EnumPtr(native.UploadTaskType_SYNC),
		OwnerId:           utils.StringPtr("owner-sync-" + t.Name()),
	}
	if err := db.GetDB().Create(syncRec).Error; err != nil {
		t.Fatalf("create sync record: %v", err)
	}
	if db.HasActiveUploadTaskByHash(hash) {
		t.Fatal("只有 SYNC 记录时不应算作有活跃上传任务")
	}

	uploadRec := &entity.UploadRecordORM{
		FileName:          utils.StringPtr("u.jpg"),
		FileSize:          utils.Uint64Ptr(1),
		ParentId:          utils.StringPtr("root"),
		FileHash:          &hash,
		TempPath:          utils.StringPtr("/tmp/u.jpg"),
		TargetProviderIds: utils.StringPtr("[]"),
		Status:            utils.EnumPtr(native.LocationStatus_PPENDING),
		TaskStatus:        utils.EnumPtr(native.UploadStatus_PENDING),
		TaskType:          utils.EnumPtr(native.UploadTaskType_UPLOAD),
		OwnerId:           utils.StringPtr("owner-upload-" + t.Name()),
	}
	if err := db.GetDB().Create(uploadRec).Error; err != nil {
		t.Fatalf("create upload record: %v", err)
	}
	if !db.HasActiveUploadTaskByHash(hash) {
		t.Fatal("存在 PENDING 的 UPLOAD 记录时应为 true")
	}
}
