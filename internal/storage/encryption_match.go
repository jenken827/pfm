package storage

import (
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm-proto/proto/gen/native"
)

// LocationMatchesTargetEncryption 判断一个已完成的副本能否直接满足目标目录的加密要求。
//
// 规则：
//   - 副本加密状态与目标一致 → 可复用；
//   - 目标要求加密，但该 provider 没有 encryption_key → 它只能落明文，
//     明文就是该 provider 的最终形态，不能因为 encrypted=false 反复重传；
//   - 其余不匹配 → 需要重传（明文目录里的加密副本也一样）。
//
// service 层的秒传分支与 storage 层的分发都走这一条规则，避免两边判断漂移。
func LocationMatchesTargetEncryption(providerID uint32, encrypted, targetEncrypt bool) bool {
	return locationMatchesTargetEncryption(providerCanEncrypt(providerID), encrypted, targetEncrypt)
}

// locationMatchesTargetEncryption 是去掉全局存储注册表依赖的纯函数，便于单测。
func locationMatchesTargetEncryption(canEncrypt, encrypted, targetEncrypt bool) bool {
	if encrypted == targetEncrypt {
		return true
	}
	if targetEncrypt && !canEncrypt {
		return true
	}
	return false
}

// providerCanEncrypt provider 是否配置了加密密钥（没有密钥只能落明文）。
func providerCanEncrypt(providerID uint32) bool {
	st := GetStorage(providerID)
	if st == nil {
		return false
	}
	pcfg := st.GetProviderConfig()
	return pcfg != nil && pcfg.EncryptionKey != ""
}

// completedEncryptMap 取每个 provider 首个已完成分片的加密状态。
//
// 与 service 层的同名判断保持一致：同一文件各分片必须同态，取首个即可。
func completedEncryptMap(locations []*entity.FileLocationORM) map[uint32]bool {
	result := make(map[uint32]bool)
	for _, loc := range locations {
		if loc.ProviderId == nil || loc.Status == nil || *loc.Status != int32(native.LocationStatus_PCOMPLETED) {
			continue
		}
		pid := *loc.ProviderId
		if _, exists := result[pid]; exists {
			continue
		}
		result[pid] = loc.Encrypted != nil && *loc.Encrypted
	}
	return result
}

// providersNeedingUpload 返回目标 provider 里需要（重新）上传的项。
//
// completed 只表示分片完整，不代表加密状态满足目标目录；encrypted 是
// completedEncryptMap 的结果。canEncrypt 抽成参数，便于覆盖「本地 provider
// 没有加密密钥」这类无法满足加密要求的情况。
func providersNeedingUpload(
	targetIDs []uint32,
	completed, encrypted map[uint32]bool,
	targetEncrypt bool,
	canEncrypt func(uint32) bool,
) []uint32 {
	need := make([]uint32, 0, len(targetIDs))
	for _, pid := range targetIDs {
		if !completed[pid] || !locationMatchesTargetEncryption(canEncrypt(pid), encrypted[pid], targetEncrypt) {
			need = append(need, pid)
		}
	}
	return need
}
