package database

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"youmeet/internal/adapters/repositories"

	"gorm.io/driver/sqlite"
)

type SQLiteClient struct {
	gormClient
}

func NewSQLiteClient(ctx context.Context, dbPath string) (repositories.DBClient, error) {
	path, query, _ := strings.Cut(dbPath, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return nil, fmt.Errorf("parse SQLite connection parameters: %w", err)
	}
	params.Del("_timeout")
	params.Set("_busy_timeout", "250")
	client, err := openGORM(ctx, sqlite.Open(path+"?"+params.Encode()))
	if err != nil {
		return nil, fmt.Errorf("open SQLite client: %w", err)
	}
	// Keep an in-memory database alive on its original connection.
	if path == ":memory:" || path == "file::memory:" || params.Get("mode") == "memory" {
		pool, err := client.db.DB()
		if err != nil {
			return nil, fmt.Errorf("get in-memory SQLite pool: %w", err)
		}
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
		pool.SetConnMaxLifetime(0)
	}
	return &SQLiteClient{gormClient: client}, nil
}
