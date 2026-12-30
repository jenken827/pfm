package db

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// UserOIDCIdentity 本地用户与外部 OIDC 主体（issuer + subject）的映射。
// PFM 的 users 保留为业务用户档案；该表只负责登录身份关联。
type UserOIDCIdentity struct {
	Id        uint32 `gorm:"primaryKey;autoIncrement"`
	UserId    string `gorm:"not null;size:36;index:idx_pfm_oidc_identity_user;uniqueIndex:idx_pfm_oidc_identity_user_issuer,priority:1"`
	Issuer    string `gorm:"not null;size:255;uniqueIndex:idx_pfm_oidc_identity_issuer_subject,priority:1;uniqueIndex:idx_pfm_oidc_identity_user_issuer,priority:2"`
	Subject   string `gorm:"not null;size:255;uniqueIndex:idx_pfm_oidc_identity_issuer_subject,priority:2"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (UserOIDCIdentity) TableName() string { return "user_oidc_identities" }

const oidcIdentityUserIssuerIndex = "idx_pfm_oidc_identity_user_issuer"

// ensureOIDCIdentityUserIssuerIndex 修正旧版本误把该索引建成"仅 issuer 唯一"的问题。
// 正确的不变式是同一 issuer 下允许每个本地用户各绑定一个主体，因此索引必须是
// (user_id, issuer)。旧索引会拦住除第一个用户以外的所有 OIDC 登录。
func ensureOIDCIdentityUserIssuerIndex() error {
	indexes, err := db.Migrator().GetIndexes(&UserOIDCIdentity{})
	if err != nil {
		return fmt.Errorf("list OIDC identity indexes: %w", err)
	}
	for _, idx := range indexes {
		if idx.Name() != oidcIdentityUserIssuerIndex {
			continue
		}
		cols := idx.Columns()
		if len(cols) == 2 && strings.EqualFold(cols[0], "user_id") && strings.EqualFold(cols[1], "issuer") {
			return nil
		}
		if err := db.Migrator().DropIndex(&UserOIDCIdentity{}, oidcIdentityUserIssuerIndex); err != nil {
			return fmt.Errorf("drop legacy OIDC identity index: %w", err)
		}
		return createOIDCIdentityUserIssuerIndex()
	}
	return createOIDCIdentityUserIssuerIndex()
}

func createOIDCIdentityUserIssuerIndex() error {
	if err := db.Migrator().CreateIndex(&UserOIDCIdentity{}, oidcIdentityUserIssuerIndex); err != nil {
		return fmt.Errorf("create composite OIDC identity index: %w", err)
	}
	return nil
}

func GetOIDCIdentity(issuer, subject string) (*UserOIDCIdentity, error) {
	var row UserOIDCIdentity
	if err := db.Where("issuer = ? AND subject = ?", issuer, subject).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func GetOIDCIdentityByUser(userID, issuer string) (*UserOIDCIdentity, error) {
	var row UserOIDCIdentity
	if err := db.Where("user_id = ? AND issuer = ?", userID, issuer).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func CreateOIDCIdentity(row *UserOIDCIdentity) error {
	return db.Create(row).Error
}

func DeleteOIDCIdentitiesByUser(userID string) error {
	return db.Where("user_id = ?", userID).Delete(&UserOIDCIdentity{}).Error
}

// Ensure deletion helpers compile with gorm import even if future extensions use transactions.
var _ = gorm.ErrRecordNotFound
