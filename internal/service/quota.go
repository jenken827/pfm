package service

import (
	"errors"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
	"github.com/jenken827/pfm/internal/quota"
	"github.com/jenken827/pfm/utils"
	"gorm.io/gorm"
)

// quotaErr 把配额校验/写入错误翻译成对外业务错误。
// 配额超限属于请求无法满足（与"文件过大"同类），其它错误按数据库/内部错误处理。
func quotaErr(err error) *models.Err {
	if err == nil {
		return nil
	}
	code := native.RespCode_DB_ERROR
	if quota.IsExceeded(err) {
		code = native.RespCode_PARAMS_ERROR
	}
	return &models.Err{E: err, C: code}
}

// checkQuotaForUpload 预检查：按即将写入的 size 与同名旧文件 size 判断额度。
func checkQuotaForUpload(ownerID string, newSize, oldSize uint64) *models.Err {
	return quotaErr(quota.Check(ownerID, newSize, oldSize))
}

// writeFileWithQuota 在配额锁内完成检查并执行文件记录写入。
func writeFileWithQuota(ownerID string, newSize, oldSize uint64, write func() error) *models.Err {
	return quotaErr(quota.CheckWrite(ownerID, newSize, oldSize, write))
}

// checkQuotaForOverwriteFile 按覆盖目标（overwriteID，可为空）计算旧文件 size 后预检查。
// 旧文件已被删除或不存在时按新增整个文件计算。
func checkQuotaForOverwriteFile(ownerID string, newSize uint64, overwriteID string) *models.Err {
	oldSize := uint64(0)
	if overwriteID != "" {
		file, err := db.GetFileByID(overwriteID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return &models.Err{E: err, C: native.RespCode_DB_ERROR}
		}
		if file != nil {
			oldSize = utils.DerefUint64(file.Size)
		}
	}
	return checkQuotaForUpload(ownerID, newSize, oldSize)
}
