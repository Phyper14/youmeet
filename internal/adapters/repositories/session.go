// session.go
package repositories

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"youmeet/internal/core/domain/auth"
)

type SessionRepository struct {
	db DBClient
}

var _ auth.SessionRepository = (*SessionRepository)(nil)

func NewSessionRepository(db DBClient) *SessionRepository {
	return &SessionRepository{db: db}
}

func (r *SessionRepository) Replace(ctx context.Context, session auth.Session) error {
	if _, err := r.db.WithContext(ctx).InsertOnConflict(&session, []string{"user_id"}, []string{"token_digest", "expires_at"}); err != nil {
		return fmt.Errorf("upsert session: %w", err)
	}
	return nil
}

func (r *SessionRepository) GetByDigest(ctx context.Context, digest string) (auth.Session, error) {
	var session auth.Session
	err := r.db.WithContext(ctx).First(&session, "token_digest = ?", digest)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return auth.Session{}, auth.ErrInvalidSession
	}
	if err != nil {
		return auth.Session{}, fmt.Errorf("read session: %w", err)
	}
	return session, nil
}
