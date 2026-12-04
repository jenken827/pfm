package cmd

import (
	"fmt"
	"time"

	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/internal/db"
	"github.com/spf13/cobra"
)

// appAuditCmd 应用访问审计维护（保留策略不自动跑，交给运维定时任务）
var appAuditCmd = &cobra.Command{
	Use:   "app-audit",
	Short: "应用访问审计（只增不删，按需清理）",
	Long: `应用访问审计。

/api/app/** 的每次调用都会异步写一行 app_access_logs（凭据 / 属主 / 路径 / 状态码 /
字节数 / 耗时 / 来源 IP），用于异常凭据排查与越权尝试定位。

  pfm app-audit prune --days 90 [--dry-run]

不自动清理：保留多久是运维决策（建议 90 天），别让审计表无限长。`,
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

var (
	appAuditDays   int
	appAuditDryRun bool
)

var appAuditPruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "清理早于 N 天的审计行",
	RunE: func(cmd *cobra.Command, args []string) error {
		if appAuditDays <= 0 {
			return fmt.Errorf("--days 必须大于 0")
		}
		if err := initMcpCmdEnv(); err != nil {
			return err
		}
		before := time.Now().AddDate(0, 0, -appAuditDays)
		if appAuditDryRun {
			var n int64
			if err := db.GetDB().Model(&entity.AppAccessLogORM{}).
				Where("created_at < ?", before).Count(&n).Error; err != nil {
				return err
			}
			fmt.Printf("将清理 %d 条（早于 %s）\n", n, before.Format(time.RFC3339))
			return nil
		}
		n, err := db.PurgeAppAccessLogsBefore(before)
		if err != nil {
			return err
		}
		fmt.Printf("已清理 %d 条（早于 %s）\n", n, before.Format(time.RFC3339))
		return nil
	},
}

func init() {
	rootCmd.AddCommand(appAuditCmd)
	appAuditCmd.AddCommand(appAuditPruneCmd)
	appAuditPruneCmd.Flags().IntVar(&appAuditDays, "days", 90, "保留天数（早于 N 天前删除）")
	appAuditPruneCmd.Flags().BoolVar(&appAuditDryRun, "dry-run", false, "只统计不删除")
}
