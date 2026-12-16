// http_contract.go
package handlers

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mattn/go-sqlite3"

	"youmeet/internal/core/domain/appointment"
)

const BodyLimit = 4 * 1024

type ErrorResponse struct {
	Error     string `json:"error"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func DecodeJSON(c *gin.Context, dst any, fields ...string) error {
	buf, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, BodyLimit))
	if err != nil {
		return err
	}
	return DecodeJSONObject(buf, dst, fields...)
}

// DecodeJSONObject validates the exact JSON keys before binding.
func DecodeJSONObject(buf []byte, dst any, fields ...string) error {
	if !utf8.Valid(buf) {
		return errors.New("invalid JSON encoding")
	}
	reader := json.NewDecoder(bytes.NewReader(buf))
	token, err := reader.Token()
	if err != nil || token != json.Delim('{') {
		return errors.New("expected a JSON object")
	}
	remaining := make(map[string]bool, len(fields))
	for _, field := range fields {
		remaining[field] = true
	}
	for reader.More() {
		token, err := reader.Token()
		key, ok := token.(string)
		if err != nil || !ok || !remaining[key] {
			return errors.New("invalid JSON field")
		}
		delete(remaining, key)
		var value json.RawMessage
		if err := reader.Decode(&value); err != nil {
			return err
		}
	}
	if err := json.Unmarshal(buf, dst); err != nil {
		return err
	}
	return binding.Validator.ValidateStruct(dst)
}

func ParseUUID(raw string) (uuid.UUID, bool) {
	id, err := uuid.Parse(raw)
	return id, err == nil && id != uuid.Nil && strings.EqualFold(raw, id.String())
}

func WriteError(c *gin.Context, operation string, status int, code, message string) {
	id := uuid.NewString()
	if status >= http.StatusInternalServerError {
		slog.Error("request failed", "timestamp", time.Now().UTC(), "request_id", id, "operation_id", operation, "status", status, "error", code)
	}
	c.JSON(status, ErrorResponse{Error: code, Message: message, RequestID: id})
}

func WriteStorageError(c *gin.Context, operation string, err error) {
	if errors.Is(err, context.Canceled) && errors.Is(c.Request.Context().Err(), context.Canceled) {
		c.Abort()
		return
	}
	var sqlite sqlite3.Error
	var postgres *pgconn.PgError
	var transport *net.OpError
	if errors.Is(err, appointment.ErrScheduleTemporarilyUnavailable) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) || pgconn.SafeToRetry(err) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.As(err, &transport) ||
		(errors.As(err, &sqlite) && (sqlite.Code == sqlite3.ErrBusy || sqlite.Code == sqlite3.ErrLocked)) ||
		(errors.As(err, &postgres) && (postgres.Code == "57P01" || postgres.Code == "57P02" || postgres.Code == "57P03" || postgres.Code == "53300" || (len(postgres.Code) == 5 && postgres.Code[:2] == "08"))) {
		WriteError(c, operation, http.StatusServiceUnavailable, "unavailable", "Service temporarily unavailable")
		return
	}
	WriteError(c, operation, http.StatusInternalServerError, "internal_error", "Unexpected server error")
}
