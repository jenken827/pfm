package db_test

import (
	"strings"
	"testing"

	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/dbtest"
)

// TestAutoMigrateCreatesSchemaIndexes 全新库必须由 autoMigrate 建出两个索引不变式：
// files 的 partial 唯一索引（gorm tag 无法表达 WHERE）与 upload_records 的复合唯一索引。
// 历史数据回填清理后，这两个索引是"新库也正确"的唯一保证，不能被误删。
func TestAutoMigrateCreatesSchemaIndexes(t *testing.T) {
	dbtest.Setup(t) // 内部已跑 db.Init → autoMigrate
	// MySQL 没有 partial index，同目录重名退化为服务层校验（见 db.ensureFilesUniqueIndex）
	if dbtest.Dialect != "sqlite3" {
		t.Skip("只验证 SQLite 的 partial unique index；其他方言见 mysql_schema_test.go")
	}
	gdb := db.GetDB()

	indexSQL := func(name string) string {
		t.Helper()
		var def string
		if err := gdb.Raw(
			`SELECT COALESCE((SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?), '')`,
			name).Row().Scan(&def); err != nil {
			t.Fatalf("query index %s: %v", name, err)
		}
		return strings.ToUpper(def)
	}

	filesIdx := indexSQL("idx_f_npi")
	if !strings.Contains(filesIdx, "UNIQUE") || !strings.Contains(filesIdx, "WHERE") ||
		!strings.Contains(filesIdx, "DELETED_AT IS NULL") {
		t.Fatalf("idx_f_npi 应为 partial unique index, got %q", filesIdx)
	}

	uploadIdx := indexSQL("idx_ur_fh_owner")
	if !strings.Contains(uploadIdx, "UNIQUE") {
		t.Fatalf("idx_ur_fh_owner 应为 unique index, got %q", uploadIdx)
	}

	oidcIdx := indexSQL("idx_pfm_oidc_identity_user_issuer")
	if !strings.Contains(oidcIdx, "UNIQUE") || !strings.Contains(oidcIdx, "USER_ID") ||
		!strings.Contains(oidcIdx, "ISSUER") {
		t.Fatalf("idx_pfm_oidc_identity_user_issuer 应为 (user_id, issuer) 复合唯一索引, got %q", oidcIdx)
	}

	if oldIdx := indexSQL("idx_ur_fh"); oldIdx != "" {
		t.Fatalf("旧的全局唯一索引 idx_ur_fh 不应存在: %q", oldIdx)
	}
}

// TestEnsureOIDCIdentityIndexRepairsLegacyIndex 旧库里的索引可能只建在 issuer 上，
// 启动迁移必须把它修成 (user_id, issuer)，否则同一 issuer 只能登录一个本地用户。
func TestEnsureOIDCIdentityIndexRepairsLegacyIndex(t *testing.T) {
	if dbtest.Dialect != "sqlite3" {
		t.Skip("旧索引修复测试使用 SQLite 的 SQL 语法；其他方言由同一迁移逻辑处理")
	}
	dbtest.Setup(t)

	gdb := db.GetDB()
	if err := gdb.Migrator().DropIndex(&db.UserOIDCIdentity{}, "idx_pfm_oidc_identity_user_issuer"); err != nil {
		t.Fatalf("drop current index: %v", err)
	}
	if err := gdb.Exec("CREATE UNIQUE INDEX idx_pfm_oidc_identity_user_issuer ON user_oidc_identities(issuer)").Error; err != nil {
		t.Fatalf("create legacy index: %v", err)
	}

	db.Init() // 重新走启动迁移
	issuer := "https://issuer.example/application/o/" + t.Name()
	if err := db.CreateOIDCIdentity(&db.UserOIDCIdentity{
		UserId: "legacy-user-1", Issuer: issuer, Subject: "subject-1",
	}); err != nil {
		t.Fatalf("create first identity: %v", err)
	}
	if err := db.CreateOIDCIdentity(&db.UserOIDCIdentity{
		UserId: "legacy-user-2", Issuer: issuer, Subject: "subject-2",
	}); err != nil {
		t.Fatalf("create second identity for same issuer: %v", err)
	}
}
