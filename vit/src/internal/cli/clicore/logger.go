package clicore

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

const logDisabled = slog.LevelError + 1

type customLogHandler struct {
	w         io.Writer
	level     slog.Level
	showLevel bool // Whether to show the level prefix (info / error / debug)
}

func (h *customLogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *customLogHandler) Handle(_ context.Context, r slog.Record) error {
	if h.showLevel {
		// Verbose mode: show padded level
		level := strings.ToUpper(r.Level.String())
		level = fmt.Sprintf("%-5s", level) // "INFO ", "ERROR", "DEBUG"
		fmt.Fprintf(h.w, "%s %s", level, r.Message)
	} else {
		// Normal mode: just the message
		fmt.Fprint(h.w, r.Message)
	}

	// Add attributes if any
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(h.w, " %s=%v", a.Key, a.Value)
		return true
	})

	fmt.Fprintln(h.w)
	return nil
}

func (h *customLogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return h
}

func (h *customLogHandler) WithGroup(name string) slog.Handler {
	return h
}

func newCliLogger(opt OutputOpt) *slog.Logger {
	level := logLevel(opt)
	var handler slog.Handler

	if opt.JSON {
		handler = slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})
	} else if opt.Debug {
		handler = slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
			Level:     level,
			AddSource: true,
		})
	} else {
		handler = &customLogHandler{
			w:         os.Stderr,
			level:     level,
			showLevel: opt.Verbose,
		}
	}
	return slog.New(handler)
}

func logLevel(opt OutputOpt) slog.Level {
	switch {
	case opt.Debug:
		return slog.LevelDebug
	case opt.Verbose:
		return slog.LevelInfo
	case opt.JSON:
		return slog.LevelWarn
	}
	return logDisabled
}
