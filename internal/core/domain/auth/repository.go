package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"youmeet/internal/core/domain/user"
)

// Service interface para autenticação
type Service interface {
	Register(ctx context.Context, req *RegisterRequest) (*user.User, error)
	Login(ctx context.Context, req *AuthRequest) (*AuthResponse, error)
	ValidateToken(ctx context.Context, token string) (*user.User, error)
}

var (
	ErrAccountNotFound    = errors.New("account not found")
	ErrDuplicateAccount   = errors.New("account already exists")
	ErrInvalidRole        = errors.New("invalid role")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidSession     = errors.New("invalid session")
)

type AccountRepository interface {
	GetByEmail(context.Context, string) (*user.User, error)
	GetByID(context.Context, uuid.UUID) (*user.User, error)
	CreateAccount(context.Context, NewAccount) error
}

type SessionRepository interface {
	Replace(context.Context, Session) error
	GetByDigest(context.Context, string) (Session, error)
}
