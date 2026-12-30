package api

import (
	"github.com/jenken827/pfm-proto/proto/gen/entity"
	"github.com/jenken827/pfm/internal/db"
)

type userRow struct {
	UserId   *string
	Username *string
	Email    *string
	Avatar   *string
}

func dbGetUserImpl(userID string) (*entity.UserORM, error) { return db.GetUserByID(userID) }
func dbIsAdminImpl(userID string) bool                     { return db.IsAdmin(userID) }
