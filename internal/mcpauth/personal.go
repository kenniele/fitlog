package mcpauth

import (
	"context"
	"errors"
)

// PersonalOwnerID is positive only for a grant approved from a Telegram profile.
// Zero designates an existing single-owner grant, validated under the original binding.
type accessGrant struct {
	PersonalOwnerID int64
	Scope           string
}

type ownerKey struct{}

func OwnerID(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(ownerKey{}).(int64)
	return id, ok && id > 0
}

const profileCodePrefix = "fitlog-profile-"

func (s *Server) IssueLoginCode(ctx context.Context, ownerID int64) (string, error) {
	if ownerID <= 0 {
		return "", errors.New("invalid profile owner")
	}
	code := profileCodePrefix + randomToken()
	if err := s.store.SetLoginCode(ctx, ownerID, s.loginDigest(code)); err != nil {
		return "", err
	}
	return code, nil
}

func (s *Server) loginDigest(code string) string { return digest(s.binding + "\x00" + code) }

func (s *Server) RevokePersonal(ctx context.Context, ownerID int64) error {
	if ownerID <= 0 {
		return errors.New("invalid profile owner")
	}
	return s.store.DeletePersonal(ctx, ownerID)
}

func (s *postgresStore) SetLoginCode(ctx context.Context, ownerID int64, hash string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO mcp_personal_connections(owner_id,login_hash,login_expires_at)
		VALUES ($1,$2,now()+interval '10 minutes')
		ON CONFLICT (owner_id) DO UPDATE SET login_hash=EXCLUDED.login_hash, login_expires_at=EXCLUDED.login_expires_at`, ownerID, hash)
	return err
}

func (s *postgresStore) DeletePersonal(ctx context.Context, ownerID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM mcp_personal_connections WHERE owner_id=$1`, ownerID)
	return err
}
