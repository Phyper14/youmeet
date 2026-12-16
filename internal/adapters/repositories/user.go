package repositories

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"youmeet/internal/core/domain/auth"
	"youmeet/internal/core/domain/service"
	"youmeet/internal/core/domain/user"
)

type UserRepository struct {
	db DBClient
}

func NewUserRepository(db DBClient) *UserRepository {
	return &UserRepository{db: db}
}

func (r *UserRepository) Create(ctx context.Context, u *user.User) error {
	return r.db.Create(u)
}

func (r *UserRepository) GetByID(ctx context.Context, id uuid.UUID) (*user.User, error) {
	return r.findAccount(ctx, "id = ?", id.String())
}

func (r *UserRepository) GetByEmail(ctx context.Context, email string) (*user.User, error) {
	return r.findAccount(ctx, "email = ?", email)
}

func (r *UserRepository) findAccount(ctx context.Context, predicate string, value driver.Value) (*user.User, error) {
	var account user.User
	if err := r.db.WithContext(ctx).First(&account, predicate, value); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, auth.ErrAccountNotFound
		}
		return nil, fmt.Errorf("find account: %w", err)
	}
	return &account, nil
}

func (r *UserRepository) CreateAccount(ctx context.Context, account auth.NewAccount) error {
	return r.db.Transaction(ctx, func(tx DBClient) error {
		inserted, err := tx.InsertOnConflict(&account.User, []string{"email"}, nil)
		if err != nil {
			return fmt.Errorf("insert account: %w", err)
		}
		if inserted == 0 {
			return auth.ErrDuplicateAccount
		}
		switch {
		case account.Company != nil:
			err = NewCompanyRepository(tx).CreateCompany(ctx, account.Company)
		case account.Professional != nil:
			err = NewProfessionalRepository(tx).CreateProfessional(ctx, account.Professional)
		}
		if err != nil {
			return fmt.Errorf("insert account profile: %w", err)
		}
		return nil
	})
}

type CompanyRepository struct {
	db DBClient
}

func NewCompanyRepository(db DBClient) *CompanyRepository {
	return &CompanyRepository{db: db}
}

func (r *CompanyRepository) CreateCompany(ctx context.Context, company *user.Company) error {
	return r.db.Create(company)
}

func (r *CompanyRepository) GetCompanyByID(ctx context.Context, id uuid.UUID) (*user.Company, error) {
	var company user.Company
	err := r.db.First(&company, "id = ?", id)
	return &company, err
}

func (r *CompanyRepository) GetCompanyByUserID(ctx context.Context, userID uuid.UUID) (*user.Company, error) {
	var company user.Company
	err := r.db.First(&company, "user_id = ?", userID)
	return &company, err
}

type ProfessionalRepository struct {
	db DBClient
}

func NewProfessionalRepository(db DBClient) *ProfessionalRepository {
	return &ProfessionalRepository{db: db}
}

func (r *ProfessionalRepository) CreateProfessional(ctx context.Context, professional *user.Professional) error {
	return r.db.Create(professional)
}

func (r *ProfessionalRepository) GetProfessionalByID(ctx context.Context, id uuid.UUID) (*user.Professional, error) {
	var professional user.Professional
	if err := r.db.WithContext(ctx).First(&professional, "id = ?", id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, service.ErrOfferingNotFound
		}
		return nil, fmt.Errorf("read professional: %w", err)
	}
	return &professional, nil
}

func (r *ProfessionalRepository) GetProfessionalByUserID(ctx context.Context, userID uuid.UUID) (*user.Professional, error) {
	var professional user.Professional
	err := r.db.First(&professional, "user_id = ?", userID)
	return &professional, err
}

func (r *ProfessionalRepository) ListByCompanyID(ctx context.Context, companyID uuid.UUID) ([]*user.Professional, error) {
	var professionals []*user.Professional
	err := r.db.Find(&professionals, "company_id = ?", companyID)
	return professionals, err
}

func (r *ProfessionalRepository) FindIndependentByUserID(ctx context.Context, userID uuid.UUID) (uuid.UUID, error) {
	var profiles []user.Professional
	if err := r.db.WithContext(ctx).Where("user_id = ?", userID).FindIDPage(&profiles, 2); err != nil {
		return uuid.Nil, fmt.Errorf("find independent professional: %w", err)
	}
	if len(profiles) != 1 || profiles[0].CompanyID != nil {
		return uuid.Nil, user.ErrIndependentProfileRequired
	}
	return profiles[0].ID, nil
}
