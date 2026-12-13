package mdd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metadata-driven/mdd/driver"
	"github.com/metadata-driven/mdd/meta"
)

type Application[C any] struct {
	application
}

type application struct {
	owner  any
	schema *schema
	logger atomic.Pointer[slog.Logger]

	connMu sync.Mutex
	conn   map[*driver.Database]driver.Connection
}

func (a *application) applicationCore() *application { return a }

// Logger returns the application's logger, defaulting to slog.Default().
func (a *application) Logger() *slog.Logger {
	if logger := a.logger.Load(); logger != nil {
		return logger
	}
	return slog.Default()
}

// SetLogger configures the logger inherited by new contexts.
// A nil logger restores the default.
func (a *application) SetLogger(logger *slog.Logger) {
	a.logger.Store(logger)
}

func (a *application) Close() (result error) {
	defer func() {
		if result != nil {
			a.Logger().Error("mdd: close failed", "err", result)
		}
	}()
	a.connMu.Lock()
	defer a.connMu.Unlock()
	var errs []error
	for db, conn := range a.conn {
		if err := conn.Close(); err != nil {
			errs = append(errs, fmt.Errorf("mdd: close %s: %w", db.Name, err))
		}
		delete(a.conn, db)
	}
	return errors.Join(errs...)
}

func (a *application) Open(config meta.Config) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = toError(r)
		}
		if err != nil {
			a.Logger().Error("mdd: open failed", "err", err)
		}
	}()
	schema := schemaByConfig(config)
	if err := schema.prepare(); err != nil {
		return fmt.Errorf("mdd: %w", err)
	}
	a.conn = map[*driver.Database]driver.Connection{}
	a.schema = schema
	if err := a.initPredefined(); err != nil {
		_ = a.Close()
		return fmt.Errorf("mdd: initialize predefined records: %w", err)
	}
	return
}

func (a *application) initPredefined() error {
	return safeCall(func() {
		for _, db := range a.schema.databases {
			var tx driver.Transaction
			func() {
				defer func() {
					if tx != nil {
						tx.Rollback()
					}
				}()
				for _, item := range a.schema.items {
					if item.source != db.Name {
						continue
					}
					if tx == nil {
						tx = must(a.getConn(db).OpenTransaction(context.Background()))
					}
					values := make(driver.DataObject, len(item.values))
					for name, value := range item.values {
						values[name] = driver.Cast(value, item.table.ColumnByName(name).Type, false)
					}
					must(tx.Set(item.table.Name, item.id, values))
				}
				if tx != nil {
					check(tx.Commit())
					tx = nil
				}
			}()
		}
	})
}

func (a *Application[C]) Execute(c context.Context, fn func(*C)) error {
	_, err := a.execute(c, nil, nil, "", false, fn)
	return err
}

// ExecuteReadOnly runs fn without writing to storage. Add and Set affect only
// objects in memory. Read-only mode starts before OnInit and all open
// transactions roll back on exit.
func (a *Application[C]) ExecuteReadOnly(c context.Context, fn func(*C)) error {
	_, err := a.execute(c, nil, nil, "", true, fn)
	return err
}

// ServeHTTP implements http.Handler by running the context's HandleHTTP method
// in a transaction using the request's context and response writer.
// The context's log messages have an [http] prefix by default.
// Responses are written as HandleHTTP runs.
// Errors are logged and their HTTP status is sent if the response has not started.
func (a *Application[C]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const logPrefix = "http"
	var base *Context
	var err error
	if _, ok := any((*C)(nil)).(webContext); ok {
		base, err = a.execute(nil, w, r, logPrefix, false, func(ctx *C) {
			any(ctx).(webContext).HandleHTTP()
		})
	} else {
		err = fmt.Errorf("mdd: context %T must implement HandleHTTP()", (*C)(nil))
		withLogPrefix(a.Logger(), logPrefix).Error("mdd: execution failed", "err", err)
	}
	if err != nil && (base == nil || !base.responseStarted) {
		status := HTTPStatusCode(err)
		http.Error(w, http.StatusText(status), status)
	}
}

// ListenAndServe starts an HTTP server with the application as its handler.
// It blocks while serving and logs the error when the server exits.
func (a *Application[C]) ListenAndServe(addr string) {
	if err := http.ListenAndServe(addr, a.owner.(http.Handler)); err != nil {
		a.Logger().Error("mdd: HTTP server stopped", "addr", addr, "err", err)
	}
}

func (a *Application[C]) execute(
	c context.Context,
	w io.Writer,
	r *http.Request,
	logPrefix string,
	readOnly bool,
	fn func(*C),
) (base *Context, err error) {
	if r != nil {
		c = r.Context()
	}
	if c == nil {
		c = context.Background()
	}
	defer func() {
		if base != nil {
			defer func() {
				if base.timeoutCancel != nil {
					base.timeoutCancel()
				}
			}()
		}
		if r := recover(); r != nil {
			err = toError(r)
			if base != nil {
				base.rollback()
				base.Logger().ErrorContext(base.Context, "mdd: execution failed", "err", err)
			} else {
				withLogPrefix(a.Logger(), logPrefix).ErrorContext(c, "mdd: execution failed", "err", err)
			}
		}
	}()
	ctx := new(C)
	core := any(ctx).(interface{ contextCore() *Context }).contextCore()
	core.initContext(c, ctx, &a.application, w, r)
	base = core
	base.readOnly = readOnly
	base.SetLogPrefix(logPrefix)
	check(base.Err())
	if hook, ok := any(ctx).(interface{ OnInit() }); ok {
		hook.OnInit()
	}
	fn(ctx)
	if readOnly {
		check(base.Err())
		base.rollback()
	} else {
		base.commit()
	}
	return base, nil
}

// Cron executes fn in a new transaction at each period boundary until c is
// canceled. Runs do not overlap; boundaries missed during a run are skipped.
// Each run's log messages have a [cron] prefix by default.
// Period boundaries are measured from the Unix epoch. A nonpositive period
// causes a panic. Cron blocks until the context is canceled.
func (a *Application[C]) Cron(c context.Context, period time.Duration, fn func(ctx *C)) {
	if period <= 0 {
		panic("mdd: cron period must be positive")
	}
	if c == nil {
		c = context.Background()
	}
	for c.Err() == nil {
		now := time.Now().UnixNano()
		next := time.Unix(0, now).Add(period - time.Duration(now)%period)
		for dt := time.Until(next); dt > 0 && c.Err() == nil; dt = time.Until(next) {
			time.Sleep(max(10*time.Microsecond, min(15*time.Second, dt)))
		}
		if c.Err() != nil {
			return
		}
		_, _ = a.execute(c, nil, nil, "cron", false, fn)
	}
}

func (a *application) getConn(db *driver.Database) driver.Connection {
	a.connMu.Lock()
	defer a.connMu.Unlock()

	if conn := a.conn[db]; conn != nil {
		return conn
	}
	conn := must(driver.NewConnection(db))
	if conn == nil {
		panic("mdd: invalid connection")
	}
	a.conn[db] = conn
	return conn
}
