package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"youmeet/internal/core/domain/auth"
	"youmeet/internal/core/domain/user"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

const accountDBBudget = 2 * time.Second

type AuthService struct {
	userRepo auth.AccountRepository
	sessions auth.SessionRepository
	now      func() time.Time
}

func NewAuthService(userRepo auth.AccountRepository, sessions auth.SessionRepository, now func() time.Time) *AuthService {
	return &AuthService{userRepo: userRepo, sessions: sessions, now: now}
}

func (s *AuthService) Register(ctx context.Context, req *auth.RegisterRequest) (*user.User, error) {
	if req.Role != "client" && req.Role != "company" && req.Role != "professional" {
		return nil, auth.ErrInvalidRole
	}
	lookup, cancelLookup := context.WithTimeout(ctx, accountDBBudget)
	deadline, _ := lookup.Deadline()
	_, err := s.userRepo.GetByEmail(lookup, req.Email)
	remaining := time.Until(deadline)
	cancelLookup()
	if err == nil {
		return nil, auth.ErrDuplicateAccount
	}
	if !errors.Is(err, auth.ErrAccountNotFound) {
		return nil, fmt.Errorf("lookup account: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	now := time.Now().UTC()
	account := auth.NewAccount{User: user.User{
		ID: uuid.New(), Name: req.Name, Email: req.Email,
		PasswordHash: string(hash), Role: req.Role, CreatedAt: now,
	}}
	switch req.Role {
	case "company":
		account.Company = &user.Company{
			ID: uuid.New(), UserID: account.User.ID, Name: req.Name, CreatedAt: now,
		}
	case "professional":
		account.Professional = &user.Professional{
			ID: uuid.New(), UserID: account.User.ID, Name: req.Name, CreatedAt: now,
		}
	}
	// Password hashing has a separate CPU cost and does not consume the DB budget.
	write, cancelWrite := context.WithTimeout(ctx, remaining)
	defer cancelWrite()
	if err := s.userRepo.CreateAccount(write, account); err != nil {
		return nil, fmt.Errorf("register account: %w", err)
	}
	return &account.User, nil
}

func (s *AuthService) Login(ctx context.Context, req *auth.AuthRequest) (*auth.AuthResponse, error) {
	lookup, cancelLookup := context.WithTimeout(ctx, accountDBBudget)
	deadline, _ := lookup.Deadline()
	account, err := s.userRepo.GetByEmail(lookup, req.Email)
	remaining := time.Until(deadline)
	cancelLookup()
	if errors.Is(err, auth.ErrAccountNotFound) {
		return nil, auth.ErrInvalidCredentials
	}
	if err != nil {
		return nil, fmt.Errorf("lookup login account: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(req.Password)); err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return nil, auth.ErrInvalidCredentials
		}
		return nil, fmt.Errorf("verify password hash: %w", err)
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, fmt.Errorf("generate session token: %w", err)
	}
	session := auth.Session{
		UserID: account.ID, TokenDigest: sessionDigest(secret[:]), ExpiresAt: s.now().UTC().Add(time.Hour),
	}
	write, cancelWrite := context.WithTimeout(ctx, remaining)
	defer cancelWrite()
	if err := s.sessions.Replace(write, session); err != nil {
		return nil, fmt.Errorf("replace session: %w", err)
	}
	return &auth.AuthResponse{Token: base64.RawURLEncoding.EncodeToString(secret[:]), User: account}, nil
}

func (s *AuthService) ValidateToken(ctx context.Context, token string) (*user.User, error) {
	if len(token) != base64.RawURLEncoding.EncodedLen(32) {
		return nil, auth.ErrInvalidSession
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(secret) != 32 {
		return nil, auth.ErrInvalidSession
	}
	lookup, cancel := context.WithTimeout(ctx, accountDBBudget)
	defer cancel()
	session, err := s.sessions.GetByDigest(lookup, sessionDigest(secret))
	if errors.Is(err, auth.ErrInvalidSession) {
		return nil, auth.ErrInvalidSession
	}
	if err != nil {
		return nil, fmt.Errorf("lookup session: %w", err)
	}
	if !s.now().Before(session.ExpiresAt) {
		return nil, auth.ErrInvalidSession
	}
	account, err := s.userRepo.GetByID(lookup, session.UserID)
	if errors.Is(err, auth.ErrAccountNotFound) {
		return nil, auth.ErrInvalidSession
	}
	if err != nil {
		return nil, fmt.Errorf("lookup session account: %w", err)
	}
	return account, nil
}

func sessionDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
