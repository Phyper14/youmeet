package repositories

import (
	"context"
	"database/sql"
)

// DBClient interface genérica para operações de banco de dados
type DBClient interface {
	WithContext(context.Context) DBClient
	Transaction(context.Context, func(DBClient) error) error
	TransactionWithOptions(context.Context, *sql.TxOptions, func(DBClient) error) error
	InsertOnConflict(value any, keyColumns, updateColumns []string) (int64, error)
	DialectName() string
	Close() error
	Create(value interface{}) error
	First(dest interface{}, conds ...interface{}) error
	Find(dest interface{}, conds ...interface{}) error
	FindIDPage(dest any, limit int) error
	SelectColumns(columns []string) DBClient
	UpdateFields(model any, fields map[string]any) (int64, error)
	Where(query interface{}, args ...interface{}) DBClient
	Delete(value interface{}, conds ...interface{}) error
	AutoMigrate(dst ...interface{}) error
}
