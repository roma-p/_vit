package clicore

import (
	"log/slog"
	"testing"
)

func TestLogLevelKeepsJSONStderrToWarnings(t *testing.T) {
	cases := []struct {
		opt  OutputOpt
		want slog.Level
	}{
		{OutputOpt{}, logDisabled},
		{OutputOpt{JSON: true}, slog.LevelWarn},
		{OutputOpt{JSON: true, Verbose: true}, slog.LevelInfo},
		{OutputOpt{JSON: true, Debug: true}, slog.LevelDebug},
		{OutputOpt{Verbose: true}, slog.LevelInfo},
	}
	for _, c := range cases {
		if got := logLevel(c.opt); got != c.want {
			t.Errorf("%+v: got %v, want %v", c.opt, got, c.want)
		}
	}
}
