package db

import (
	"context"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
)

// CreateAppAccessLog 落一条 /api/app/** 的审计行。
//
// 审计是旁路：写失败只影响"有没有记录"，**不能**影响请求本身，所以调用方应当异步调用。
func CreateAppAccessLog(row *entity.AppAccessLogORM) error {
	return db.Create(row).Error
}

// CreateAppAccessLogContext 带超时的版本（异步写入用，避免慢 SQL 堆 goroutine）
func CreateAppAccessLogContext(ctx context.Context, row *entity.AppAccessLogORM) error {
	return db.WithContext(ctx).Create(row).Error
}

// PurgeAppAccessLogsBefore 删除早于 before 的审计行（保留策略由运维决定，不自动跑）
func PurgeAppAccessLogsBefore(before time.Time) (int64, error) {
	res := db.Where("created_at < ?", before).Delete(&entity.AppAccessLogORM{})
	return res.RowsAffected, res.Error
}

// CountAppAccessLogs 统计某凭据的调用次数（排查异常凭据用）
func CountAppAccessLogs(credentialID uint32) (int64, error) {
	var n int64
	err := db.Model(&entity.AppAccessLogORM{}).Where("credential_id = ?", credentialID).Count(&n).Error
	return n, err
}
