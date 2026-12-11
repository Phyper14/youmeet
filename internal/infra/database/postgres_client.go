package database

import (
	"context"
	"fmt"

	"youmeet/internal/adapters/repositories"

	"gorm.io/driver/postgres"
)

type PostgresClient struct {
	gormClient
}

func NewPostgresClient(ctx context.Context, dsn string) (repositories.DBClient, error) {
	client, err := openGORM(ctx, postgres.Open(dsn))
	if err != nil {
		return nil, fmt.Errorf("open PostgreSQL client: %w", err)
	}
	return &PostgresClient{gormClient: client}, nil
}
