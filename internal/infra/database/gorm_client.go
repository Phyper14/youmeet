// gorm_client.go
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"youmeet/internal/adapters/repositories"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type gormClient struct {
	db *gorm.DB
}

var _ repositories.DBClient = (*gormClient)(nil)

func openGORM(ctx context.Context, dialect gorm.Dialector) (gormClient, error) {
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
	if err != nil {
		return gormClient{}, fmt.Errorf("open database: %w", err)
	}
	pool, err := db.DB()
	if err != nil {
		return gormClient{}, fmt.Errorf("get database pool: %w", err)
	}
	if err := pool.PingContext(ctx); err != nil {
		return gormClient{}, errors.Join(fmt.Errorf("ping database: %w", err), pool.Close())
	}
	pool.SetMaxOpenConns(8)
	pool.SetMaxIdleConns(4)
	pool.SetConnMaxLifetime(30 * time.Minute)
	return gormClient{db: db}, nil
}

func (c *gormClient) WithContext(ctx context.Context) repositories.DBClient {
	return &gormClient{db: c.db.WithContext(ctx)}
}

func (c *gormClient) Transaction(ctx context.Context, run func(repositories.DBClient) error) error {
	return c.TransactionWithOptions(ctx, nil, run)
}

func (c *gormClient) TransactionWithOptions(ctx context.Context, opts *sql.TxOptions, run func(repositories.DBClient) error) error {
	err := c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return run(&gormClient{db: tx})
	}, opts)
	if err != nil {
		return fmt.Errorf("database transaction: %w", err)
	}
	return nil
}

func (c *gormClient) InsertOnConflict(value any, keyColumns, updateColumns []string) (int64, error) {
	if len(keyColumns) == 0 {
		return 0, fmt.Errorf("insert on conflict requires key columns")
	}

	columns := make([]clause.Column, len(keyColumns))
	for i, name := range keyColumns {
		columns[i] = clause.Column{Name: name}
	}
	conflict := clause.OnConflict{
		Columns:   columns,
		DoNothing: len(updateColumns) == 0,
		DoUpdates: clause.AssignmentColumns(updateColumns),
	}
	result := c.db.Clauses(conflict).Create(value)
	if result.Error != nil {
		return 0, fmt.Errorf("insert on conflict: %w", result.Error)
	}
	return result.RowsAffected, nil
}

func (c *gormClient) DialectName() string {
	return c.db.Name()
}

func (c *gormClient) Close() error {
	pool, err := c.db.DB()
	if err != nil {
		return fmt.Errorf("get database pool to close: %w", err)
	}
	if err := pool.Close(); err != nil {
		return fmt.Errorf("close database pool: %w", err)
	}
	return nil
}

func (c *gormClient) Create(value any) error {
	return c.db.Create(value).Error
}

func (c *gormClient) First(dest any, conds ...any) error {
	return c.db.First(dest, conds...).Error
}

func (c *gormClient) Find(dest any, conds ...any) error {
	return c.db.Find(dest, conds...).Error
}

func (c *gormClient) FindIDPage(dest any, limit int) error {
	return c.db.Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}}).Limit(limit).Find(dest).Error
}

func (c *gormClient) SelectColumns(columns []string) repositories.DBClient {
	return &gormClient{db: c.db.Select(columns)}
}

func (c *gormClient) UpdateFields(model any, fields map[string]any) (int64, error) {
	result := c.db.Model(model).Updates(fields)
	return result.RowsAffected, result.Error
}

func (c *gormClient) Where(query any, args ...any) repositories.DBClient {
	return &gormClient{db: c.db.Where(query, args...)}
}

func (c *gormClient) Delete(value any, conds ...any) error {
	return c.db.Delete(value, conds...).Error
}

func (c *gormClient) AutoMigrate(dst ...any) error {
	return c.db.AutoMigrate(dst...)
}
