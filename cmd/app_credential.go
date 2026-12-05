package cmd

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/internal/auth"
	"github.com/jenken827/pfm/internal/db"
	"github.com/jenken827/pfm/utils"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

// appCredentialCmd 应用接入凭据管理（签发 / 列出 / 撤销）
var appCredentialCmd = &cobra.Command{
	Use:   "app-credential",
	Short: "应用接入凭据管理（第三方应用的长期凭据）",
	Long: `应用接入凭据管理。

给自研业务应用（如 homekeeper）的服务端签发长期凭据，让它们把附件字节存到 PFM，
自己只留元数据（与相册备份共享同一份物理副本，BLAKE3 秒传）。

  pfm app-credential create --user <用户名> --client homekeeper --root <目录ID> \
      --scopes read,write,delete,ticket [--name 标签] [--days 365] [--ticket-ttl 600]
  pfm app-credential list [--user <用户名>]
  pfm app-credential revoke <id>

令牌明文只在 create 时打印一次，库里只存 sha256。凭据只能操作 --root 这一棵子树：
root 必须是该用户名下的目录（应用视角的 "/"）。撤销 = 删行，立即失效。`,
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

var (
	appCredCreateCmd = &cobra.Command{
		Use:   "create",
		Short: "签发一个应用凭据（明文只输出一次）",
		RunE:  runAppCredentialCreate,
	}
	appCredListCmd = &cobra.Command{
		Use:   "list",
		Short: "列出应用凭据（不含明文）",
		RunE:  runAppCredentialList,
	}
	appCredRevokeCmd = &cobra.Command{
		Use:   "revoke <id>",
		Short: "撤销应用凭据（立即失效）",
		Args:  cobra.ExactArgs(1),
		RunE:  runAppCredentialRevoke,
	}
)

var (
	appCredUser      string
	appCredClient    string
	appCredName      string
	appCredRoot      string
	appCredScopes    string
	appCredDays      int
	appCredTicketTTL uint32
)

func init() {
	rootCmd.AddCommand(appCredentialCmd)
	appCredentialCmd.AddCommand(appCredCreateCmd, appCredListCmd, appCredRevokeCmd)

	appCredCreateCmd.Flags().StringVar(&appCredUser, "user", "", "归属用户名（必填）")
	appCredCreateCmd.Flags().StringVar(&appCredClient, "client", "", "应用标识，如 homekeeper（必填）")
	appCredCreateCmd.Flags().StringVar(&appCredName, "name", "", "凭据标签（如「记账-生产」）")
	appCredCreateCmd.Flags().StringVar(&appCredRoot, "root", "", "命名空间根目录 file_id（必填，应用只能看这棵子树）")
	appCredCreateCmd.Flags().StringVar(&appCredScopes, "scopes", "read,write,delete,ticket", "逗号分隔的权限：read,write,delete,ticket")
	appCredCreateCmd.Flags().IntVar(&appCredDays, "days", 365, "有效天数（0 = 不过期）")
	appCredCreateCmd.Flags().Uint32Var(&appCredTicketTTL, "ticket-ttl", 600, "预览/下载票据的有效期上限（秒）")
	_ = appCredCreateCmd.MarkFlagRequired("user")
	_ = appCredCreateCmd.MarkFlagRequired("client")
	_ = appCredCreateCmd.MarkFlagRequired("root")

	appCredListCmd.Flags().StringVar(&appCredUser, "user", "", "只看某个用户的凭据")
}

// runAppCredentialCreate 签发应用凭据
func runAppCredentialCreate(cmd *cobra.Command, args []string) error {
	if err := initMcpCmdEnv(); err != nil {
		return err
	}
	ownerID, err := resolveCredentialOwner(strings.TrimSpace(appCredUser))
	if err != nil {
		return err
	}
	clientID := strings.ToLower(strings.TrimSpace(appCredClient))
	if clientID == "" {
		return errors.New("--client 不能为空")
	}
	rootID := strings.TrimSpace(appCredRoot)
	if err := checkMcpRootFolder(rootID, ownerID); err != nil {
		return err
	}
	scopes, parseErr := auth.ParseAppScopes(appCredScopes)
	if parseErr != nil {
		return parseErr
	}
	if scopes.IsZero() {
		return errors.New("--scopes 至少要给一个：read,write,delete,ticket")
	}
	ttl, ttlErr := normalTicketTTL(appCredTicketTTL)
	if ttlErr != nil {
		return ttlErr
	}

	plain, hash, err := auth.GenerateAppToken()
	if err != nil {
		return err
	}
	label := strings.TrimSpace(appCredName)
	if label == "" {
		label = clientID
	}
	row := &entity.AppCredentialORM{
		OwnerId:             proto.String(ownerID),
		ClientId:            proto.String(clientID),
		Name:                proto.String(label),
		TokenHash:           proto.String(hash),
		Scopes:              proto.String(scopes.String()),
		RootFolderId:        proto.String(rootID),
		MaxTicketTtlSeconds: utils.Uint32Ptr(uint32(ttl.Seconds())),
		Enabled:             utils.BoolPtr(true),
		DisabledReason:      proto.String(""),
	}
	if appCredDays > 0 {
		expireAt := time.Now().Add(time.Duration(appCredDays) * 24 * time.Hour)
		row.ExpiresAt = &expireAt
	}
	if err := db.CreateAppCredential(row); err != nil {
		return fmt.Errorf("保存凭据失败: %w", err)
	}

	// stdout 只放令牌明文，方便 `pfm app-credential create ... > token.txt`
	fmt.Println(plain)
	fmt.Fprintf(os.Stderr, "已为 %s 签发应用凭据 #%d：应用=%s 标签=%s scopes=%s 根目录=%s 票据上限=%s 过期=%s\n",
		appCredUser, utils.DerefUint32(row.Id), clientID, label, scopes.String(), rootID,
		ttl.String(), describeExpire(row.ExpiresAt))
	fmt.Fprintln(os.Stderr, "令牌只显示这一次，请立刻填进业务应用的配置；它只能操作根目录这棵子树。")
	return nil
}

// runAppCredentialList 列出应用凭据
func runAppCredentialList(cmd *cobra.Command, args []string) error {
	if err := initMcpCmdEnv(); err != nil {
		return err
	}
	ownerID := ""
	if strings.TrimSpace(appCredUser) != "" {
		resolved, err := resolveCredentialOwner(strings.TrimSpace(appCredUser))
		if err != nil {
			return err
		}
		ownerID = resolved
	}
	rows, err := db.ListAppCredentials(ownerID)
	if err != nil {
		return fmt.Errorf("查询凭据失败: %w", err)
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "没有应用凭据")
		return nil
	}
	resolver := db.NewFilePathResolver()
	userRoots := make(map[string]string)
	fmt.Printf("%-6s %-10s %-12s %-14s %-28s %-24s %-8s %-22s %-22s\n",
		"ID", "用户", "应用", "标签", "根目录", "scopes", "启用", "过期", "最后使用")
	for _, row := range rows {
		fmt.Printf("%-6d %-10s %-12s %-14s %-28s %-24s %-8v %-22s %-22s\n",
			utils.DerefUint32(row.Id), shortUser(utils.DerefString(row.OwnerId)),
			utils.DerefString(row.ClientId), utils.DerefString(row.Name),
			credentialRootPath(row, resolver, userRoots),
			utils.DerefString(row.Scopes), utils.DerefBool(row.Enabled),
			describeExpire(row.ExpiresAt), describeTime(row.LastUsedAt, "从未"),
		)
	}
	return nil
}

// credentialRootPath 渲染凭据的权限目录（相对用户根），例如 /homekeeper。
//
// 取不到可读路径时退回 root file_id，保证这一列始终有值；userRoots 缓存
// owner → 用户根目录，避免同一 owner 的多条凭据重复查 user_spaces。
func credentialRootPath(row *entity.AppCredentialORM, resolver *db.FilePathResolver, userRoots map[string]string) string {
	rootID := utils.DerefString(row.RootFolderId)
	if rootID == "" {
		return "-"
	}
	ownerID := utils.DerefString(row.OwnerId)
	stopAt, ok := userRoots[ownerID]
	if !ok {
		if space, err := db.GetUserSpaceByUserID(ownerID); err == nil && space != nil {
			stopAt = utils.DerefString(space.RootFileId)
		}
		userRoots[ownerID] = stopAt
	}
	if stopAt == "" {
		// 没有 UserSpace 时不要拼上用户根目录的 UUID，直接显示 root id
		return rootID
	}
	if path, err := resolver.DirPath(rootID, stopAt); err == nil && path != "" {
		return path
	}
	return rootID
}

// runAppCredentialRevoke 撤销应用凭据
func runAppCredentialRevoke(cmd *cobra.Command, args []string) error {
	if err := initMcpCmdEnv(); err != nil {
		return err
	}
	id, err := strconv.ParseUint(strings.TrimSpace(args[0]), 10, 32)
	if err != nil {
		return fmt.Errorf("凭据 id 必须是数字: %q", args[0])
	}
	affected, err := db.DeleteAppCredential(uint32(id))
	if err != nil {
		return fmt.Errorf("撤销凭据失败: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("凭据 #%d 不存在", id)
	}
	fmt.Printf("已撤销应用凭据 #%d\n", id)
	return nil
}

// resolveCredentialOwner 用户名 → user_id
func resolveCredentialOwner(username string) (string, error) {
	if username == "" {
		return "", errors.New("--user 不能为空")
	}
	user, err := db.GetUserByUsername(username)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", fmt.Errorf("用户 %q 不存在（先用 pfm user add 创建）", username)
		}
		return "", fmt.Errorf("查询用户失败: %w", err)
	}
	ownerID := utils.DerefString(user.UserId)
	if ownerID == "" {
		return "", fmt.Errorf("用户 %q 没有 user_id，数据异常", username)
	}
	return ownerID, nil
}

// normalTicketTTL 票据上限收敛到 [30s, 1h]（与接口侧同一口径）
func normalTicketTTL(seconds uint32) (time.Duration, error) {
	if seconds == 0 {
		return auth.AppCredentialDefaultTicketTTL, nil
	}
	ttl := time.Duration(seconds) * time.Second
	if ttl < 30*time.Second {
		return 0, errors.New("--ticket-ttl 最少 30 秒")
	}
	if ttl > auth.AppCredentialMaxTicketTTL {
		ttl = auth.AppCredentialMaxTicketTTL
	}
	return ttl, nil
}
