package service

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
	"github.com/jenken827/pfm/utils"
)

// 相册备份的两个目录辅助接口不能越过 owner 边界：
// 第二账号若仍拿着第一账号的目标目录 ID，必须被拒绝，而不是在对方目录下
// 新建自己的年/月或编号子目录（随后上传会因目标子目录归自己所有而成功）。
func TestAlbumDirectoryHelpersRejectOtherUsersParent(t *testing.T) {
	dbtest.Setup(t)

	ownerID := uuid.New().String()
	parentID := createTestFolder(t, ownerID, "album-"+ownerID, "")
	attackerID := uuid.New().String()

	t.Run("get-or-create-subfolder", func(t *testing.T) {
		_, mErr := GetOrCreateSubfolder(
			webdavTestCtx(attackerID),
			&native.GetOrCreateSubfolderReq{ParentId: utils.StringPtr(parentID)},
		)
		if mErr == nil {
			t.Fatal("must reject a parent owned by another user")
		}
		folders, err := db.GetSubfoldersByParentID(parentID, attackerID)
		if err != nil {
			t.Fatalf("query subfolders failed: %v", err)
		}
		if len(folders) != 0 {
			t.Fatalf("must not create folders under another user's parent, got %d", len(folders))
		}
	})

	t.Run("ensure-dir-path", func(t *testing.T) {
		_, mErr := EnsureDirPath(
			webdavTestCtx(attackerID),
			&native.EnsureDirPathReq{
				ParentId: utils.StringPtr(parentID),
				Path:     utils.StringPtr("2027/01"),
			},
		)
		if mErr == nil {
			t.Fatal("must reject a parent owned by another user")
		}
		dir, err := db.FindFileByParentAndName(parentID, "2027", attackerID)
		if err != nil {
			t.Fatalf("query target path failed: %v", err)
		}
		if dir != nil {
			t.Fatalf("must not create %q under another user's parent", "2027")
		}
	})
}

func TestAlbumDirectoryHelpersAllowOwnParent(t *testing.T) {
	dbtest.Setup(t)

	ownerID := uuid.New().String()
	parentID := createTestFolder(t, ownerID, "album-"+ownerID, "")
	ctx := webdavTestCtx(ownerID)

	sub, mErr := GetOrCreateSubfolder(
		ctx,
		&native.GetOrCreateSubfolderReq{ParentId: utils.StringPtr(parentID)},
	)
	if mErr != nil {
		t.Fatalf("owner must be allowed: %v", mErr.E)
	}
	if sub.GetFolderId() == "" {
		t.Fatal("owner expects a subfolder id")
	}

	resp, mErr := EnsureDirPath(
		ctx,
		&native.EnsureDirPathReq{
			ParentId: utils.StringPtr(parentID),
			Path:     utils.StringPtr("2027/01"),
		},
	)
	if mErr != nil {
		t.Fatalf("owner must be allowed: %v", mErr.E)
	}
	if resp.GetFolderId() == "" {
		t.Fatal("owner expects a month folder id")
	}
}
