package service

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/utils"
	"lukechampine.com/blake3"
)

// 一次完整的应用接入闭环：建目录 → 上传（秒传口径）→ stat → 签票据 → 越界被拒 → 删除。
//
// 这是"PFM 作为应用文件后端"最小可用路径的回归用例：任何一环的授权漏检都会让
// 越界那一步变绿，所以它同时是授权收口的哨兵。

func TestAppUploadStatTicketDeleteFlow(t *testing.T) {
	tree := newAppTestTree(t)
	ctx := appTestCtx(tree.userID, tree.appRoot,
		auth.AppScopeRead|auth.AppScopeWrite|auth.AppScopeDelete|auth.AppScopeTicket)

	// 1. 建目录（mkdir -p，路径相对命名空间根）
	dirResp, err := AppEnsureDir(ctx, &native.AppEnsureDirReq{Path: utils.StringPtr("2026/10")})
	if err != nil {
		t.Fatalf("ensure dir failed: %v", err)
	}
	folderID := dirResp.GetFolderId()
	if folderID == "" {
		t.Fatal("ensure dir returned empty folder id")
	}
	if found, fErr := db.FindFileByParentAndName(tree.appRoot, "2026", tree.userID); fErr != nil || found == nil {
		t.Fatalf("2026 folder must be created under app root: %v", fErr)
	}

	// 2. 上传（按真实 BLAKE3 计算，命中 PFM 的秒传口径）
	content := []byte("fake jpeg bytes for app upload test")
	hasher := blake3.New(32, nil)
	_, _ = hasher.Write(content)
	hash := hex.EncodeToString(hasher.Sum(nil))

	upResp, upErr := AppUploadSmall(ctx, &native.AppUploadSmallReq{
		ParentId: utils.StringPtr(folderID),
		Name:     utils.StringPtr("att-1.jpg"),
		Size:     utils.Uint64Ptr(uint64(len(content))),
		Hash:     utils.StringPtr(hash),
		Content:  content,
	})
	if upErr != nil {
		t.Fatalf("upload failed: %v", upErr.E)
	}
	fileID := upResp.GetFileId()
	if fileID == "" {
		t.Fatal("upload returned empty file id")
	}

	// 3. stat
	stat, statErr := AppFileStat(ctx, &native.AppFileStatReq{FileId: utils.StringPtr(fileID)})
	if statErr != nil {
		t.Fatalf("stat failed: %v", statErr.E)
	}
	if stat.GetSize() != uint64(len(content)) || stat.GetHash() != hash {
		t.Fatalf("stat = size %d hash %s, want %d / %s", stat.GetSize(), stat.GetHash(), len(content), hash)
	}
	if stat.GetIsFolder() {
		t.Fatal("uploaded file must not be a folder")
	}

	// 4. 票据：TTL 被凭据上限（10 分钟）收窄，路径指向单文件流
	ticket, tickErr := AppFileTicket(ctx, &native.AppFileTicketReq{
		FileId:     utils.StringPtr(fileID),
		Purpose:    utils.StringPtr("download"),
		TtlSeconds: utils.Uint32Ptr(86400), // 请求一天，凭据只准 10 分钟
	})
	if tickErr != nil {
		t.Fatalf("ticket failed: %v", tickErr.E)
	}
	remaining := time.Until(time.Unix(ticket.GetExpireAt(), 0))
	if remaining > 11*time.Minute {
		t.Fatalf("ticket ttl = %v, must be capped by credential (10m)", remaining)
	}
	if !strings.Contains(ticket.GetPath(), fileID) || !strings.Contains(ticket.GetPath(), "ticket=") {
		t.Fatalf("ticket path = %q", ticket.GetPath())
	}
	if strings.Contains(ticket.GetPath(), "pfm_app_") {
		t.Fatal("ticket path must never contain the app token")
	}

	// 5. 越界：别人的目录 / 命名空间外的目录一律 NOT_FOUND
	err = AuthorizeAppFolder(ctx, tree.sibling, auth.AppScopeWrite)
	if err == nil || err.C != native.RespCode_NOT_FOUND {
		t.Fatalf("upload into sibling folder must be NOT_FOUND, got %v", err)
	}
	_, upErr2 := AppUploadSmall(ctx, &native.AppUploadSmallReq{
		ParentId: utils.StringPtr(tree.sibling),
		Name:     utils.StringPtr("evil.jpg"),
		Size:     utils.Uint64Ptr(4),
		Hash:     utils.StringPtr(hash),
		Content:  []byte("evil"),
	})
	if upErr2 == nil || upErr2.C != native.RespCode_NOT_FOUND {
		t.Fatalf("out-of-scope upload must be NOT_FOUND, got %v", upErr2)
	}

	// 6. 删除（软删：默认作用域查不到，但仍在回收站里）
	if delErr := AppFileDelete(ctx, &native.AppFileDeleteReq{Ids: []string{fileID}}); delErr != nil {
		t.Fatalf("delete failed: %v", delErr.E)
	}
	if _, getErr := db.GetFileByID(fileID); getErr == nil {
		t.Fatal("deleted file must not be visible in default scope")
	}
	trash, trashErr := db.GetFilesByIDsUnscoped([]string{fileID})
	if trashErr != nil || len(trash) != 1 || trash[0].DeletedAt == nil || !trash[0].DeletedAt.Valid {
		t.Fatalf("deleted file must stay in trash (unscoped row with deleted_at), got %v / %v", trash, trashErr)
	}
}

func TestAppUploadSmallRejectsBadInput(t *testing.T) {
	tree := newAppTestTree(t)
	ctx := appTestCtx(tree.userID, tree.appRoot, auth.AppScopeWrite)

	newReq := func() *native.AppUploadSmallReq {
		return &native.AppUploadSmallReq{
			ParentId: utils.StringPtr(tree.appRoot),
			Name:     utils.StringPtr("x.jpg"),
			Size:     utils.Uint64Ptr(3),
			Hash:     utils.StringPtr(strings.Repeat("a", 64)),
			Content:  []byte("abc"),
		}
	}

	cases := []struct {
		name string
		mod  func(*native.AppUploadSmallReq)
		want native.RespCode
	}{
		{"path in name", func(r *native.AppUploadSmallReq) { r.Name = utils.StringPtr("a/b.jpg") }, native.RespCode_PARAMS_ERROR},
		{"short hash", func(r *native.AppUploadSmallReq) { r.Hash = utils.StringPtr("abc") }, native.RespCode_PARAMS_ERROR},
		{"size mismatch", func(r *native.AppUploadSmallReq) { r.Size = utils.Uint64Ptr(99) }, native.RespCode_PARAMS_ERROR},
		{"empty content", func(r *native.AppUploadSmallReq) { r.Content = nil }, native.RespCode_PARAMS_ERROR},
	}
	for _, c := range cases {
		req := newReq()
		c.mod(req)
		_, err := AppUploadSmall(ctx, req)
		if err == nil || err.C != c.want {
			t.Fatalf("%s: code = %v, want %v", c.name, err, c.want)
		}
	}
}
