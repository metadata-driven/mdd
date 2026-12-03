package mdd

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"time"
)

// Logger returns the context's logger with its current prefix applied.
func (ctx *Context) Logger() *slog.Logger {
	if ctx.prefixedLogger != nil {
		return ctx.prefixedLogger
	}
	if ctx.logger != nil {
		return ctx.logger
	}
	if ctx.inheritedLogger != nil {
		return ctx.inheritedLogger
	}
	return slog.Default()
}

// SetLogger configures the logger for this context. A nil logger restores the
// inherited logger. The context's prefix applies to either logger.
func (ctx *Context) SetLogger(logger *slog.Logger) {
	if logger != nil {
		// Loggers derived from ctx.Logger() may already carry a context prefix.
		if handler, ok := logger.Handler().(logPrefixHandler); ok {
			logger = slog.New(handler.Handler)
		}
	}
	ctx.logger = logger
	ctx.updatePrefixedLogger()
}

// SetLogPrefix adds [prefix] before each message from this context's logger.
// An empty prefix removes it.
func (ctx *Context) SetLogPrefix(prefix string) {
	ctx.logPrefix = prefix
	ctx.updatePrefixedLogger()
}

func (ctx *Context) updatePrefixedLogger() {
	ctx.prefixedLogger = nil
	if ctx.logPrefix != "" {
		ctx.prefixedLogger = withLogPrefix(ctx.Logger(), ctx.logPrefix)
	}
}

func withLogPrefix(logger *slog.Logger, prefix string) *slog.Logger {
	if prefix == "" {
		return logger
	}
	return slog.New(logPrefixHandler{
		Handler: logger.Handler(),
		prefix:  "[" + prefix + "] ",
	})
}

type logPrefixHandler struct {
	slog.Handler
	prefix string
}

func (h logPrefixHandler) Handle(ctx context.Context, record slog.Record) error {
	record.Message = h.prefix + record.Message
	return h.Handler.Handle(ctx, record)
}

func (h logPrefixHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.Handler = h.Handler.WithAttrs(attrs)
	return h
}

func (h logPrefixHandler) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

// Log writes a message at Info level. Arguments are key-value pairs or
// slog.Attr values, as in slog.Logger.Info.
func (ctx *Context) Log(message string, args ...any) {
	ctx.writeLog(slog.LevelInfo, message, args...)
}

// Logf formats a message with fmt.Sprintf and writes it at Info level.
func (ctx *Context) Logf(format string, args ...any) {
	ctx.writeLog(slog.LevelInfo, fmt.Sprintf(format, args...))
}

// LogErr writes an error at Error level with an err attribute and optional
// additional attributes. It ignores a nil error.
func (ctx *Context) LogErr(err error, args ...any) {
	if err == nil {
		return
	}
	attrs := append([]any{slog.Any("err", err)}, args...)
	ctx.writeLog(slog.LevelError, err.Error(), attrs...)
}

// LogfErr formats a message at Error level and adds an err attribute.
// It ignores a nil error.
func (ctx *Context) LogfErr(err error, format string, args ...any) {
	if err == nil {
		return
	}
	ctx.writeLog(slog.LevelError, fmt.Sprintf(format, args...), slog.Any("err", err))
}

// LogWarn writes a message at Warn level with optional attributes.
func (ctx *Context) LogWarn(message string, args ...any) {
	ctx.writeLog(slog.LevelWarn, message, args...)
}

// LogfWarn formats a message with fmt.Sprintf and writes it at Warn level.
func (ctx *Context) LogfWarn(format string, args ...any) {
	ctx.writeLog(slog.LevelWarn, fmt.Sprintf(format, args...))
}

// LogDebug writes a message at Debug level with optional attributes.
func (ctx *Context) LogDebug(message string, args ...any) {
	ctx.writeLog(slog.LevelDebug, message, args...)
}

// LogfDebug formats a message with fmt.Sprintf and writes it at Debug level.
func (ctx *Context) LogfDebug(format string, args ...any) {
	ctx.writeLog(slog.LevelDebug, fmt.Sprintf(format, args...))
}

func (ctx *Context) writeLog(level slog.Level, message string, args ...any) {
	c := ctx.Context
	if c == nil {
		c = context.Background()
	}
	logger := ctx.Logger()
	if !logger.Enabled(c, level) {
		return
	}
	var callers [1]uintptr
	// Skip runtime.Callers, writeLog, and the public logging method.
	runtime.Callers(3, callers[:])
	record := slog.NewRecord(time.Now(), level, message, callers[0])
	record.Add(args...)
	_ = logger.Handler().Handle(c, record)
}
