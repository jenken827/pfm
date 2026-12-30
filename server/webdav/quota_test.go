package webdav

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/utils"
)

// 配额超限在 WebDAV 协议层应映射为 507 Insufficient Storage，并且不产生文件记录。
func TestPutOverQuotaReturns507(t *testing.T) {
	env := newWebdavTestEnv(t)
	space, err := db.GetUserSpaceByUserID(env.userID)
	if err != nil {
		t.Fatalf("get user space: %v", err)
	}
	space.QuotaBytes = utils.Uint64Ptr(5)
	if err := db.UpdateUserSpace(space); err != nil {
		t.Fatalf("update quota: %v", err)
	}

	handler := http.StripPrefix("/dav", NewHandler("/dav"))
	user, pwd, _ := makeTestAccount(t, env, false)

	body := "0123456789"
	req := httptest.NewRequest(http.MethodPut, "/dav/over-quota.txt", strings.NewReader(body))
	req.SetBasicAuth(user, pwd)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInsufficientStorage {
		t.Fatalf("PUT over quota status = %d, want 507 (body=%q)", rec.Code, rec.Body.String())
	}
	if _, err := env.backend.Stat(context.Background(), "/over-quota.txt"); err == nil {
		t.Fatal("配额拒绝后不应创建文件记录")
	}
}
