package driver

import (
	"context"
	"errors"
	"fmt"

	"github.com/goldic/js"
)

// Connection provides access to a database through transactions.
type Connection interface {
	// OpenTransaction starts a transaction controlled by ctx.
	OpenTransaction(context.Context) (Transaction, error)
	// Close releases the resources held by the connection.
	Close() error
}

// ConnectionConstructor opens a connection using the supplied database schema.
type ConnectionConstructor = func(*Database) (Connection, error)

// Transaction reads and changes records within a driver transaction.
// Call Commit or Rollback when the transaction is no longer needed.
type Transaction interface {
	// Commit persists the transaction's changes and ends the transaction.
	Commit() error
	// Rollback discards uncommitted changes and ends the transaction.
	Rollback()

	// Get returns ErrNotFound when the record does not exist. Field values use
	// the types described by DataType. Non-empty file values must be read
	// within this transaction.
	Get(table string, id uint64) (DataObject, error)

	// Set inserts a record and returns its generated ID when id is zero.
	// For a nonzero ID it updates or creates that record and returns the ID.
	// Existing fields not present in values are preserved. Values use the types
	// described by DataType. File values are consumed before Set returns.
	Set(table string, id uint64, values DataObject) (uint64, error)

	// Increment adds each numeric value to the corresponding column of a record.
	// A missing record is not an error. Supported columns are IDs, integers and decimals.
	Increment(table string, id uint64, values DataObject) error

	// Delete removes a record. Deleting a missing record succeeds.
	Delete(table string, id uint64) error

	// Fetch delivers the main record ID and field values in Query.Fields order.
	// Values use the types described by DataType. A missing joined record supplies
	// nil for its fields. With no fields, data is nil.
	// Non-empty file values must be read within this transaction.
	// The callback may use the transaction.
	// Fetch stops successfully on ErrBreak.
	// Other callback errors are returned to the caller.
	// Drivers that cannot apply Query.SQLFilters return ErrSQLUnsupported.
	// Treat the query and its values as read-only for the duration of the call.
	Fetch(*Query, func(id uint64, data []any) error) error
}

// SQLTransaction supports native SQL statements.
type SQLTransaction interface {
	Transaction

	// FetchSQL delivers rows from a native read query in SQL column order.
	// Values are Go primitives derived from the SQL result types. Binary values
	// use []byte, and SQL NULL uses nil.
	// Each callback receives its own row slice and may retain it after returning.
	// The callback may use the transaction. ErrBreak stops delivery successfully.
	// Other callback errors are returned.
	FetchSQL(sqlStatement string, args []any, fn func(row []any) error) error

	// ExecSQL executes a statement in the current transaction. On success it
	// writes the requested result values to the non-nil output pointers.
	ExecSQL(sqlStatement string, args []any, lastInsertID *int64, affectedRows *int64) error
}

// DataObject maps column names to their values.
type DataObject = js.Object

var (
	// ErrLock indicates that a storage resource is locked.
	ErrLock = errors.New("data is locked")
	// ErrBreak stops a Fetch callback without failing the query.
	ErrBreak = errors.New("break")
	// ErrNotFound indicates that a requested record does not exist.
	ErrNotFound = notFoundError{}
	// ErrIDOutOfRange indicates an ID outside the range 0..MaxID.
	ErrIDOutOfRange = fmt.Errorf("driver: ID must be between 0 and %d", uint64(MaxID))
	// ErrUniqueConflict indicates a write that violates a uniqueness constraint.
	ErrUniqueConflict = errors.New("driver: unique constraint conflict")
	// ErrSQLUnsupported indicates that the storage driver does not support native SQL.
	ErrSQLUnsupported = errors.New("driver: SQL queries are not supported")
)

// IsBreak reports whether err is or wraps ErrBreak.
func IsBreak(err error) bool {
	return err == ErrBreak || errors.Is(err, ErrBreak)
}

// IsLockError reports whether err is or wraps ErrLock.
func IsLockError(err error) bool {
	return err == ErrLock || errors.Is(err, ErrLock)
}

type notFoundError struct{}

func (notFoundError) Error() string   { return "mdd: object not found" }
func (notFoundError) StatusCode() int { return 404 }
