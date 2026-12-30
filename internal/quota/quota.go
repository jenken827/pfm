// Package quota 实现用户存储配额的硬校验。
//
// 口径与 user_spaces.used_bytes 一致：用户所有文件（含回收站软删，不含文件夹）
// 的 size 总和。校验直接对实时求和结果判断，不依赖异步刷新的 used_bytes，
// 并用 per-user 锁把「检查 → 写文件记录」串行化，避免并发上传同时通过检查。
package quota

import (
	"errors"
	"fmt"
	"sync"

	"github.com/jenken827/pfm/internal/db"
)

// ExceededError 表示本次写入会超过用户的存储配额。
type ExceededError struct {
	OwnerID string
	Used    uint64
	Quota   uint64
	Need    uint64 // 本次写入新增的字节数（覆盖时为新旧 size 之差）
}

func (e *ExceededError) Error() string {
	return fmt.Sprintf("存储空间不足：本次需要新增 %d 字节，已用 %d / 配额 %d 字节", e.Need, e.Used, e.Quota)
}

// IsExceeded 判断错误链中是否包含配额超限错误。
func IsExceeded(err error) bool {
	var exceeded *ExceededError
	return errors.As(err, &exceeded)
}

var (
	userLocks sync.Map // map[string]*sync.Mutex
)

func lockUser(ownerID string) func() {
	value, _ := userLocks.LoadOrStore(ownerID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// Check 校验用户当前用量加上 newSize-oldSize 是否会超过配额。
// 只做检查，不持有锁到后续写入；需要与写入原子化时使用 CheckWrite。
func Check(ownerID string, newSize, oldSize uint64) error {
	unlock := lockUser(ownerID)
	defer unlock()
	return checkLocked(ownerID, newSize, oldSize)
}

// CheckWrite 在同一把 per-user 锁内完成配额检查并执行写入回调。
//
// write 只应包含本次文件记录的新增/更新（不要放网络 IO 或长时间任务），
// 否则会阻塞同一用户的其它入库请求。回调返回的写入错误原样返回；
// 配额超限时不会调用 write。
func CheckWrite(ownerID string, newSize, oldSize uint64, write func() error) error {
	unlock := lockUser(ownerID)
	defer unlock()
	if err := checkLocked(ownerID, newSize, oldSize); err != nil {
		return err
	}
	if write == nil {
		return nil
	}
	return write()
}

func checkLocked(ownerID string, newSize, oldSize uint64) error {
	// 没有归属用户的系统记录不纳入配额（正常入库路径都会写入 owner）。
	if ownerID == "" {
		return nil
	}
	space, err := db.GetUserSpaceByUserID(ownerID)
	if err != nil {
		return fmt.Errorf("读取用户空间配额失败: %w", err)
	}
	if space.QuotaBytes == nil || *space.QuotaBytes == 0 {
		return nil // 0 = 不限制
	}
	// 覆盖成更小或同样大的内容不会增加占用，不需要查已用量。
	if newSize <= oldSize {
		return nil
	}

	need := newSize - oldSize
	used, err := db.SumAllFileSizesByOwner(ownerID)
	if err != nil {
		return fmt.Errorf("统计用户已用容量失败: %w", err)
	}
	limit := *space.QuotaBytes
	if used > limit || need > limit-used {
		return &ExceededError{
			OwnerID: ownerID,
			Used:    used,
			Quota:   limit,
			Need:    need,
		}
	}
	return nil
}
