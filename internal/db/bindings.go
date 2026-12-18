package db

import (
	"context"
	"encoding/json"

	"github.com/jenken827/pfm/pkg/llog"
	"gorm.io/gorm"
)

// 本文件处理 bound_provider_ids / read_provider_ids 这类「JSON 数组里存 provider id」的列。
//
// 背景：user_spaces.bound_provider_ids、files.bound_provider_ids 与 files.read_provider_ids
// 都是 JSON 数组文本，没有外键。storage_providers 用软删（deleted_at），删掉的 provider
// 仍留在这些列里，于是出现悬空 id：请求路径会按「启用 + 未删除」过滤掉它（不影响功能），
// 但展示层只能拿未删除的 provider 列表把 id 翻成名字，翻不到就会露出裸 id（如 ID:8）。

// RemoveProviderIdsFromBindings 从 user_spaces / files 的 bound_provider_ids 以及
// files.read_provider_ids 中剔除给定 id。
//
// 必须在删除 storage_providers 的同一事务里调用：绑定列没有外键，删完 provider 就没人
// 记得清理它。tx 为 nil 时退回全局连接（仅用于运维脚本）。
func RemoveProviderIdsFromBindings(tx *gorm.DB, ids []uint32) error {
	if len(ids) == 0 {
		return nil
	}
	if tx == nil {
		tx = db
	}

	drop := make(map[uint32]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}

	if err := pruneProviderIdsColumn(tx, "user_spaces", "bound_provider_ids", drop); err != nil {
		return err
	}
	if err := pruneProviderIdsColumn(tx, "files", "bound_provider_ids", drop); err != nil {
		return err
	}
	return pruneProviderIdsColumn(tx, "files", "read_provider_ids", drop)
}

// pruneProviderIdsColumn 扫描一张表的 provider id JSON 列并逐行剔除 drop 中的 id。
//
// 只扫「显式设置过」的行（绝大多数是 '[]'）——遍历全表解析 JSON 没必要。
// 用 Table 而不是 Model：软删的文件行也要清理，否则从回收站恢复后悬空 id 会回来。
// table / column 只接受内部常量，不拼接外部输入。
func pruneProviderIdsColumn(tx *gorm.DB, table, column string, drop map[uint32]struct{}) error {
	ctx := context.Background()

	var rows []struct {
		Id          string
		ProviderIds string
	}
	if err := tx.WithContext(ctx).Table(table).
		Select("id, " + column + " AS provider_ids").
		Where(column + " IS NOT NULL AND " + column + " NOT IN ('', '[]')").
		Find(&rows).Error; err != nil {
		llog.L().Errorf("scan %s.%s failed: %v", table, column, err)
		return err
	}

	for _, row := range rows {
		filtered, changed := FilterBoundProviderIds(row.ProviderIds, drop)
		if !changed {
			continue
		}
		if err := tx.WithContext(ctx).Table(table).
			Where("id = ?", row.Id).
			Update(column, filtered).Error; err != nil {
			llog.L().Errorf("clean %s.%s failed, id: %s, err: %v", table, column, row.Id, err)
			return err
		}
		llog.L().Infof("cleaned removed provider ids from %s.%s %s: %s -> %s", table, column, row.Id, row.ProviderIds, filtered)
	}

	return nil
}

// FilterBoundProviderIds 从 JSON 数组文本中剔除 drop 里的 id。
//
// 返回值 changed=false 表示：解析失败（脏数据，原样返回）、或本来就不含要剔除的 id。
// 元素顺序保持不变（分配顺序有语义：展示顺序与下发顺序都沿用它）。
func FilterBoundProviderIds(raw string, drop map[uint32]struct{}) (string, bool) {
	if raw == "" || raw == "[]" || len(drop) == 0 {
		return raw, false
	}

	var ids []uint32
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		// 脏数据交给上层日志，这里不吞掉原文（否则可能把别人的绑定写成空数组）
		llog.L().Warnf("invalid bound_provider_ids %q: %v", raw, err)
		return raw, false
	}

	kept := make([]uint32, 0, len(ids))
	for _, id := range ids {
		if _, ok := drop[id]; ok {
			continue
		}
		kept = append(kept, id)
	}
	if len(kept) == len(ids) {
		return raw, false
	}

	out, err := json.Marshal(kept)
	if err != nil {
		return raw, false
	}
	return string(out), true
}
