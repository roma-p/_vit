package clicore

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestUsageErrorMessageCarriesTheCause(t *testing.T) {
	cause := errors.New(`expected key=value, got "seq"`)
	for _, typ := range []UsageErrorType{ErrInvalidCommand, errInvalidFlags} {
		if got := NewUsageError("query", nil, typ, cause).Message; got != `invalid command: expected key=value, got "seq"` {
			t.Errorf("%s: message = %q", typ, got)
		}
	}
}

func TestAUsageErrorIsJSONWhenJSONIsAsked(t *testing.T) {
	var out bytes.Buffer
	o := NewOutput(OutputOpt{JSON: true})
	o.Stdout, o.Stderr = &out, io.Discard

	if code := o.ProcessUsageError("UnknownCommand", []string{"unknown command: x"}, "command", "x"); code != ExitUsageError {
		t.Fatalf("exit %d", code)
	}

	var got jsonStdout
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not JSON: %q", out.String())
	}
	if got.Type != jsonStdoutTypeError || got.Error.Type != jsonStdErrUsage || got.Error.Name != "UnknownCommand" {
		t.Fatalf("got %+v", got.Error)
	}
}
