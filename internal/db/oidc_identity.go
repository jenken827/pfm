package db

import (
	"time"

	"gorm.io/gorm"
)

// UserOIDCIdentity 本地用户与外部 OIDC 主体（issuer + subject）的映射。
// PFM 的 users 保留为业务用户档案；该表只负责登录身份关联。
type UserOIDCIdentity struct {
	Id        uint32 `gorm:"primaryKey;autoIncrement"`
	UserId    string `gorm:"not null;size:36;index:idx_pfm_oidc_identity_user"`
	Issuer    string `gorm:"not null;size:255;uniqueIndex:idx_pfm_oidc_identity_issuer_subject,priority:1;uniqueIndex:idx_pfm_oidc_identity_user_issuer,priority:2"`
	Subject   string `gorm:"not null;size:255;uniqueIndex:idx_pfm_oidc_identity_issuer_subject,priority:2"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (UserOIDCIdentity) TableName() string { return "user_oidc_identities" }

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
