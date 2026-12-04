package db

import (
	"context"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"gorm.io/gorm"
)

// ===== 应用接入凭据 CRUD =====
//
// 凭据是长期凭证：库里只存明文的 sha256（唯一索引 idx_ac_hash），鉴权热路径
// GetAppCredentialByHash 必须走这个索引。撤销 = 物理删除；自动禁用 = 保留行 + enabled=false，
// 这样列表里能看清"为什么连不上"（与 webdav_accounts 同策略）。

// CreateAppCredential 创建应用凭据
//
// token_hash 重复由 idx_ac_hash 唯一索引兜底（并发下「先查后插」不可靠）。
func CreateAppCredential(credential *entity.AppCredentialORM) error {
	return db.WithContext(context.Background()).Create(credential).Error
}

// GetAppCredentialByHash 按令牌哈希查询（/api/app 鉴权的热路径）
// 返回 gorm.ErrRecordNotFound 表示凭据不存在或已被撤销。
func GetAppCredentialByHash(hash string) (*entity.AppCredentialORM, error) {
	return gorm.G[*entity.AppCredentialORM](db).
		Where("token_hash = ?", hash).
		First(context.Background())
}

// GetAppCredentialByID 按主键查询
func GetAppCredentialByID(id uint32) (*entity.AppCredentialORM, error) {
	return gorm.G[*entity.AppCredentialORM](db).
		Where("id = ?", id).
		First(context.Background())
}

// ListAppCredentials 列出凭据（ownerID 为空时列出全部，供管理员排查）
func ListAppCredentials(ownerID string) ([]*entity.AppCredentialORM, error) {
	q := gorm.G[*entity.AppCredentialORM](db)
	if ownerID != "" {
		return q.Where("owner_id = ?", ownerID).
			Order("id DESC").
			Find(context.Background())
	}
	return q.Order("id DESC").Find(context.Background())
}

// DeleteAppCredential 撤销凭据（返回受影响行数，0 表示本来就不存在）
func DeleteAppCredential(id uint32) (int64, error) {
	result := db.WithContext(context.Background()).
		Where("id = ?", id).
		Delete(&entity.AppCredentialORM{})
	return result.RowsAffected, result.Error
}

// DisableAppCredential 禁用凭据并记原因（幂等：重复禁用只更新原因）
func DisableAppCredential(id uint32, reason string) error {
	return db.WithContext(context.Background()).
		Model(&entity.AppCredentialORM{}).
		Where("id = ?", id).
		Updates(map[string]any{"enabled": false, "disabled_reason": reason}).Error
}

// EnableAppCredential 手动重新启用（清空原因）
func EnableAppCredential(id uint32) error {
	return db.WithContext(context.Background()).
		Model(&entity.AppCredentialORM{}).
		Where("id = ?", id).
		Updates(map[string]any{"enabled": true, "disabled_reason": ""}).Error
}

// DisableAppCredentialsForDeletedRoots 命名空间根被删（软删进回收站）后自动禁用相关凭据。
//
// 与 DisableWebdavAccountsForDeletedRoots 同一思路：删除成功后调一次，列表里立刻显示失效；
// 目录从回收站恢复不会自动重新启用（要用户手动开）。
func DisableAppCredentialsForDeletedRoots(rootIDs []string) error {
	if len(rootIDs) == 0 {
		return nil
	}
	return db.WithContext(context.Background()).
		Model(&entity.AppCredentialORM{}).
		Where("root_folder_id IN ?", rootIDs).
		Where("enabled = ?", true).
		Updates(map[string]any{"enabled": false, "disabled_reason": "命名空间根目录已被删除"}).Error
}

// UpdateAppCredentialLastUsed 记录凭据最后使用时间
//
// 调用方负责节流（同一凭据每分钟最多写一次），这里只做单点更新。
func UpdateAppCredentialLastUsed(id uint32, at time.Time) error {
	return db.WithContext(context.Background()).
		Model(&entity.AppCredentialORM{}).
		Where("id = ?", id).
		Update("last_used_at", at).Error
}

// CountAppCredentialsByOwner 统计某用户的凭据数（管理页展示 / 配额用）
func CountAppCredentialsByOwner(ownerID string) (int64, error) {
	return gorm.G[*entity.AppCredentialORM](db).
		Where("owner_id = ?", ownerID).
		Count(context.Background(), "*")
}
