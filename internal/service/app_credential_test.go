package service

import (
	"testing"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/utils"
)

// 凭据的 root_folder_path 是「相对用户根」的展示路径：用户根目录在库里是
// UUID 命名的隐藏节点，不能出现在 API 返回里；凭据根本身就是用户根时返回 "/"。
func TestAppCredentialRootFolderPathRelativeToUserRoot(t *testing.T) {
	tree := newAppTestTree(t)
	cases := []struct {
		name   string
		rootID string
		want   string
	}{
		{"凭据根是用户根下的子目录", tree.appRoot, "/homekeeper"},
		{"凭据根就是用户根", tree.userRoot, "/"},
		{"凭据根已失效", "missing-folder", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			infos, err := buildAppCredentialInfos([]*entity.AppCredentialORM{{
				OwnerId:      utils.StringPtr(tree.userID),
				RootFolderId: utils.StringPtr(tc.rootID),
			}})
			if err != nil {
				t.Fatalf("buildAppCredentialInfos failed: %v", err)
			}
			if len(infos) != 1 {
				t.Fatalf("got %d infos, want 1", len(infos))
			}
			if got := infos[0].GetRootFolderPath(); got != tc.want {
				t.Fatalf("root_folder_path = %q, want %q", got, tc.want)
			}
		})
	}
}
