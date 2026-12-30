package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/native"
	"github.com/jenken827/pfm/globals"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/internal/models"
)

// 外部应用自助授权（当前用于 homekeeper）。
//
// 安全模型：
//   - 应用服务端只拿得到 request_id + poll_secret；poll_secret 只由应用服务端持有，
//     且只保存哈希；浏览器地址栏里只有 request_id。
//   - 用户在 PFM 浏览器会话里登录并点“同意”后，PFM 才以该用户身份创建应用凭据。
//     凭据明文只进入内存 pending 结果，等应用服务端凭 poll_secret 轮询取走；TTL 10 分钟。
//   - 谁登录谁授权：管理员也不能替其他用户批准。
const (
	appConnectTTL     = 10 * time.Minute
	appConnectMaxRows = 2048
)

var (
	connectIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	connectPrefixSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

type connectRequest struct {
	RequestID  string
	PollHash   string
	CSRF       string
	ClientID   string
	AppName    string
	Prefix     string
	State      string // pending / approved / denied
	Token      string
	Credential uint32
	UserID     string
	Username   string
	PrefixUsed string
	Error      string
	ExpiresAt  time.Time
	CreatedAt  time.Time
}

var (
	connectMu       sync.Mutex
	connectRequests = make(map[string]*connectRequest)
)

// ConnectRequestView 供授权页展示（不含任何密钥）
type ConnectRequestView struct {
	RequestID string
	AppName   string
	ClientID  string
	Prefix    string
	CSRF      string
	ExpiresAt time.Time
}

// ConnectStatus 供应用服务端轮询
type ConnectStatus struct {
	Status       string
	Token        string
	CredentialID uint32
	Prefix       string
	PfmUserID    string
	PfmUsername  string
	Error        string
}

// CreateAppConnectRequest 应用服务端登记一个等待用户在浏览器里确认的授权请求。
func CreateAppConnectRequest(clientID, requestID, pollSecret, prefix string) *models.Err {
	clientID = strings.ToLower(strings.TrimSpace(clientID))
	if clientID != "homekeeper" {
		return &models.Err{E: errors.New("unsupported client_id"), C: native.RespCode_PARAMS_ERROR}
	}
	if !connectIDPattern.MatchString(requestID) || !connectIDPattern.MatchString(pollSecret) {
		return &models.Err{E: errors.New("invalid request_id or poll_secret"), C: native.RespCode_PARAMS_ERROR}
	}
	normalizedPrefix, err := normalizeConnectPrefix(prefix)
	if err != nil {
		return &models.Err{E: err, C: native.RespCode_PARAMS_ERROR}
	}
	csrf, rerr := randomConnectToken(24)
	if rerr != nil {
		return &models.Err{E: rerr, C: native.RespCode_INTERNAL_ERROR}
	}
	pollHash := sha256Hex(pollSecret)

	connectMu.Lock()
	defer connectMu.Unlock()
	cleanupConnectLocked(time.Now())
	if len(connectRequests) >= appConnectMaxRows {
		return &models.Err{E: errors.New("too many pending connect requests, please retry later"), C: native.RespCode_INTERNAL_ERROR}
	}
	if _, exists := connectRequests[requestID]; exists {
		return &models.Err{E: errors.New("request_id already exists"), C: native.RespCode_ALREADY_EXISTS}
	}
	now := time.Now()
	connectRequests[requestID] = &connectRequest{
		RequestID: requestID,
		PollHash:  pollHash,
		CSRF:      csrf,
		ClientID:  clientID,
		AppName:   "homekeeper",
		Prefix:    normalizedPrefix,
		State:     "pending",
		ExpiresAt: now.Add(appConnectTTL),
		CreatedAt: now,
	}
	return nil
}

// GetConnectRequestView 授权页展示请求；不存在/过期返回 nil。
func GetConnectRequestView(requestID string) *ConnectRequestView {
	connectMu.Lock()
	defer connectMu.Unlock()
	cleanupConnectLocked(time.Now())
	req, ok := connectRequests[requestID]
	if !ok || req.State != "pending" {
		return nil
	}
	return &ConnectRequestView{
		RequestID: req.RequestID, AppName: req.AppName, ClientID: req.ClientID,
		Prefix: req.Prefix, CSRF: req.CSRF, ExpiresAt: req.ExpiresAt,
	}
}

// VerifyConnectCSRF 校验授权页表单 CSRF（仅在请求仍待处理时有效）。
func VerifyConnectCSRF(requestID, csrf string) bool {
	connectMu.Lock()
	defer connectMu.Unlock()
	cleanupConnectLocked(time.Now())
	req, ok := connectRequests[requestID]
	if !ok || req.State != "pending" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(req.CSRF), []byte(csrf)) == 1
}

// ApproveConnect 以当前 PFM 用户的身份同意授权：建前缀目录 + 签发应用凭据。
// 只能由浏览器会话用户批准自己的请求。
func ApproveConnect(ctx context.Context, requestID, csrf, userID string) *models.Err {
	if userID == "" {
		return &models.Err{E: errors.New("unauthorized"), C: native.RespCode_TOKEN_INVALID}
	}
	if !VerifyConnectCSRF(requestID, csrf) {
		return &models.Err{E: errors.New("authorization request is invalid or expired"), C: native.RespCode_PARAMS_ERROR}
	}

	connectMu.Lock()
	req := connectRequests[requestID]
	if req == nil || req.State != "pending" {
		connectMu.Unlock()
		return &models.Err{E: errors.New("authorization request is invalid or expired"), C: native.RespCode_PARAMS_ERROR}
	}
	// 置为 approving：并发双击/重复提交只有一个请求能继续创建凭据。
	req.State = "approving"
	prefix := req.Prefix
	connectMu.Unlock()

	approved := false
	defer func() {
		if approved {
			return
		}
		connectMu.Lock()
		if r := connectRequests[requestID]; r != nil && r.State == "approving" {
			r.State = "pending"
		}
		connectMu.Unlock()
	}()

	user, err := db.GetUserByID(userID)
	if err != nil || user == nil {
		return &models.Err{E: errors.New("current user not found"), C: native.RespCode_NOT_FOUND}
	}
	space, err := db.GetUserSpaceByUserID(userID)
	if err != nil || space == nil || space.RootFileId == nil || *space.RootFileId == "" {
		return &models.Err{E: errors.New("根目录未配置，请联系管理员"), C: native.RespCode_PARAMS_ERROR}
	}
	rootID := *space.RootFileId
	rootFolderID := rootID
	if prefix != "" {
		folderID, ferr := ensureDirPathForOwner(userID, rootID, prefix)
		if ferr != nil {
			return &models.Err{E: fmt.Errorf("create prefix folder failed: %w", ferr), C: native.RespCode_INTERNAL_ERROR}
		}
		rootFolderID = folderID
	}

	claims := &auth.Claims{User: auth.User{
		Id: userID, Name: derefStr(user.Username), Email: derefStr(user.Email),
	}}
	credCtx := context.WithValue(ctx, globals.ContextUserKey, claims)
	scopes := "read,write,delete,ticket"
	name := "homekeeper"
	clientID := "homekeeper"
	resp, mErr := CreateAppCredential(credCtx, &native.CreateAppCredentialReq{
		ClientId:     &clientID,
		Name:         &name,
		RootFolderId: &rootFolderID,
		Scopes:       &scopes,
	})
	if mErr != nil {
		return mErr
	}
	if resp.GetPlaintext() == "" || resp.GetCredential() == nil {
		return &models.Err{E: errors.New("create app credential failed"), C: native.RespCode_INTERNAL_ERROR}
	}
	credentialID := resp.GetCredential().GetId()

	connectMu.Lock()
	req = connectRequests[requestID]
	if req == nil || req.State != "approving" {
		connectMu.Unlock()
		return &models.Err{E: errors.New("authorization request is no longer pending"), C: native.RespCode_ALREADY_EXISTS}
	}
	req.State = "approved"
	req.Token = resp.GetPlaintext()
	req.Credential = credentialID
	req.UserID = userID
	req.Username = derefStr(user.Username)
	req.PrefixUsed = prefix
	approved = true
	connectMu.Unlock()
	return nil
}

// DenyConnect 拒绝授权（仍要求 CSRF，防止第三方替用户点拒绝）。
func DenyConnect(requestID, csrf string) *models.Err {
	if !VerifyConnectCSRF(requestID, csrf) {
		return &models.Err{E: errors.New("authorization request is invalid or expired"), C: native.RespCode_PARAMS_ERROR}
	}
	connectMu.Lock()
	defer connectMu.Unlock()
	req := connectRequests[requestID]
	if req == nil || req.State != "pending" {
		return &models.Err{E: errors.New("authorization request is invalid or expired"), C: native.RespCode_PARAMS_ERROR}
	}
	req.State = "denied"
	req.Error = "user denied the authorization"
	return nil
}

// GetAppConnectStatus 供应用服务端凭 poll_secret 轮询。
// 凭据明文在过期前可重复取回（应用服务端可能因网络抖动没收到第一次响应）。
func GetAppConnectStatus(requestID, pollSecret string) ConnectStatus {
	connectMu.Lock()
	defer connectMu.Unlock()
	cleanupConnectLocked(time.Now())
	req, ok := connectRequests[requestID]
	if !ok || subtle.ConstantTimeCompare([]byte(req.PollHash), []byte(sha256Hex(pollSecret))) != 1 {
		return ConnectStatus{Status: "not_found"}
	}
	switch req.State {
	case "pending", "approving":
		return ConnectStatus{Status: "pending"}
	case "approved":
		return ConnectStatus{
			Status: "approved", Token: req.Token, CredentialID: req.Credential,
			Prefix: req.PrefixUsed, PfmUserID: req.UserID, PfmUsername: req.Username,
		}
	case "denied":
		return ConnectStatus{Status: "denied", Error: req.Error}
	default:
		return ConnectStatus{Status: "error", Error: req.Error}
	}
}

func cleanupConnectLocked(now time.Time) {
	for id, req := range connectRequests {
		if now.After(req.ExpiresAt) {
			delete(connectRequests, id)
		}
	}
}

func normalizeConnectPrefix(raw string) (string, error) {
	prefix := strings.Trim(strings.TrimSpace(raw), "/")
	if prefix == "" {
		return "", nil
	}
	if len(prefix) > 255 {
		return "", errors.New("prefix is too long")
	}
	for _, seg := range strings.Split(prefix, "/") {
		if seg == "" || seg == "." || seg == ".." || !connectPrefixSegment.MatchString(seg) {
			return "", errors.New("prefix must be safe path segments separated by '/'")
		}
	}
	return prefix, nil
}

func randomConnectToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
