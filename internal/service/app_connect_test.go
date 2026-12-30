package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/utils"
)

func TestAppConnectApproveCreatesScopedCredential(t *testing.T) {
	tree := newAppTestTree(t)
	username := "connect-" + uuid.NewString()[:8]
	empty := ""
	admin := false
	if err := db.CreateUser(&entity.UserORM{
		UserId: utils.StringPtr(tree.userID), Username: &username,
		PasswordHash: &empty, Email: utils.StringPtr(""), IsAdmin: &admin,
		Avatar: utils.StringPtr(""),
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	requestID := "req-" + uuid.NewString()
	pollSecret := "poll-" + uuid.NewString()
	if err := CreateAppConnectRequest("homekeeper", requestID, pollSecret, "homekeeper-test"); err != nil {
		t.Fatalf("create request: %v", err)
	}
	view := GetConnectRequestView(requestID)
	if view == nil || view.CSRF == "" {
		t.Fatal("request view missing csrf")
	}
	if got := GetAppConnectStatus(requestID, "wrong-secret"); got.Status != "not_found" {
		t.Fatalf("wrong poll secret status = %q", got.Status)
	}
	if err := ApproveConnect(context.Background(), requestID, view.CSRF, tree.userID); err != nil {
		t.Fatalf("approve: %v", err)
	}
	st := GetAppConnectStatus(requestID, pollSecret)
	if st.Status != "approved" || st.Token == "" || st.Prefix != "homekeeper-test" {
		t.Fatalf("status after approve = %+v", st)
	}
	rows, err := db.ListAppCredentials(tree.userID)
	if err != nil || len(rows) == 0 {
		t.Fatalf("credential not created: rows=%d err=%v", len(rows), err)
	}
	root, err := db.GetUserSpaceByUserID(tree.userID)
	if err != nil || root.RootFileId == nil {
		t.Fatalf("user space missing: %v", err)
	}
	dir, err := db.FindFileByParentAndName(*root.RootFileId, "homekeeper-test", tree.userID)
	if err != nil || dir == nil || dir.Id == nil {
		t.Fatalf("prefix folder not created: %v", err)
	}
	if *rows[0].RootFolderId != *dir.Id {
		t.Fatalf("credential root = %q, want prefix folder %q", *rows[0].RootFolderId, *dir.Id)
	}
}

func TestAppConnectDeny(t *testing.T) {
	requestID := "req-" + uuid.NewString()
	pollSecret := "poll-" + uuid.NewString()
	if err := CreateAppConnectRequest("homekeeper", requestID, pollSecret, ""); err != nil {
		t.Fatalf("create request: %v", err)
	}
	view := GetConnectRequestView(requestID)
	if err := DenyConnect(requestID, view.CSRF); err != nil {
		t.Fatalf("deny: %v", err)
	}
	st := GetAppConnectStatus(requestID, pollSecret)
	if st.Status != "denied" || st.Token != "" {
		t.Fatalf("denied status = %+v", st)
	}
}
