package storage

import (
	"reflect"
	"testing"
)

// 加密状态不匹配必须触发重传；但 provider 没有密钥时只能落明文，不能反复重传。
func TestLocationMatchesTargetEncryption(t *testing.T) {
	cases := []struct {
		name          string
		canEncrypt    bool
		encrypted     bool
		targetEncrypt bool
		want          bool
	}{
		{"加密副本用于加密目录", true, true, true, true},
		{"明文副本用于明文目录", true, false, false, true},
		{"有密钥的明文副本用于加密目录，必须重传", true, false, true, false},
		{"有密钥的加密副本用于明文目录，必须重传", true, true, false, false},
		{"无密钥 provider 只能落明文，加密目录也接受", false, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := locationMatchesTargetEncryption(tc.canEncrypt, tc.encrypted, tc.targetEncrypt); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// 回归：旧副本全部「分片完整」但都是明文，目标目录要求加密时，2/4 必须
// 进入 needUpload；本地 provider 1 没有密钥，不能被反复重传。
func TestProvidersNeedingUploadConsidersEncryption(t *testing.T) {
	target := []uint32{1, 2, 4}
	completed := map[uint32]bool{1: true, 2: true, 4: true}
	encrypted := map[uint32]bool{1: false, 2: false, 4: false}
	canEncrypt := func(pid uint32) bool { return pid != 1 }

	got := providersNeedingUpload(target, completed, encrypted, true, canEncrypt)
	if want := []uint32{2, 4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("encrypted target: got %v, want %v", got, want)
	}

	// 2/4 重传完成、已经是加密副本后，不应再要求上传。
	encrypted[2], encrypted[4] = true, true
	if got := providersNeedingUpload(target, completed, encrypted, true, canEncrypt); len(got) != 0 {
		t.Fatalf("after sync: got %v, want none", got)
	}

	// 反向：目标目录改成明文时，2/4 的加密副本要重传。
	got = providersNeedingUpload(target, completed, encrypted, false, canEncrypt)
	if want := []uint32{2, 4}; !reflect.DeepEqual(got, want) {
		t.Fatalf("plain target: got %v, want %v", got, want)
	}
}

// 未完成的 provider 无论加密状态如何都要上传。
func TestProvidersNeedingUploadIncludesIncomplete(t *testing.T) {
	got := providersNeedingUpload(
		[]uint32{1, 2},
		map[uint32]bool{1: true},
		map[uint32]bool{1: false},
		false,
		func(uint32) bool { return true },
	)
	if want := []uint32{2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
