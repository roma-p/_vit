package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	testutils "vit/internal/testhelpers"
)

// A session answers each request with its id: runs at once on one client, and the JSON-RPC errors.
func TestASessionAnswersEachRequestWithItsID(t *testing.T) {
	base, cleanup := testutils.TempDir(t, "vit-session-*")
	t.Cleanup(cleanup)
	repo := filepath.Join(base, "repo")
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "anim.ma"), []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}
	var setup bytes.Buffer
	for _, args := range [][]string{{"init", "repo"}, {"add", "repo/shot/sh010/anim", "src"}, {"add", "repo/shot/sh020/anim", "src"}} {
		if code := Run(context.Background(), Request{Args: args, Dir: base, Stdout: &setup, Stderr: &setup}); code != 0 {
			t.Fatalf("%v: %d %s", args, code, setup.String())
		}
	}
	request := func(id any, method string, params any) string {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		return string(b)
	}
	in := strings.Join([]string{
		request(1, "run", map[string]any{"cwd": filepath.Join(repo, "shot", "sh010"), "args": []string{"--json", "ls", "anim"}}),
		request("two", "run", map[string]any{"cwd": filepath.Join(repo, "shot", "sh020"), "args": []string{"--json", "ls", "anim"}}),
		request(3, "run", map[string]any{"cwd": repo, "args": []string{}}),
		request(4, "jump", nil),
		"{not json",
	}, "\n") + "\n"
	var out bytes.Buffer

	if code := Session(context.Background(), strings.NewReader(in), &out); code != 0 {
		t.Fatalf("session exit %d", code)
	}

	answers := map[string]rpcResponse{}
	var results = map[string]runResult{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r rpcResponse
		var raw struct {
			Result runResult `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil || json.Unmarshal([]byte(line), &raw) != nil {
			t.Fatalf("answer not JSON: %s", line)
		}
		answers[string(r.ID)] = r
		results[string(r.ID)] = raw.Result
	}
	if len(answers) != 5 {
		t.Fatalf("%d answers, want 5: %s", len(answers), out.String())
	}
	for id, shot := range map[string]string{"1": "sh010", `"two"`: "sh020"} {
		if r := results[id]; r.Exit != 0 || !strings.Contains(r.Stdout, shot+"/anim") {
			t.Errorf("run %s: %+v", id, r)
		}
	}
	for id, code := range map[string]int{"3": rpcInvalidParams, "4": rpcMethodNotFound, "null": rpcParseError} {
		if e := answers[id].Error; e == nil || e.Code != code {
			t.Errorf("request %s: error %+v, want code %d", id, e, code)
		}
	}
}

// A cancel notification cancels the run it names, and only it.
func TestASessionCancelsTheRunItIsAsked(t *testing.T) {
	s := &session{running: map[string]context.CancelFunc{}}
	asked, askedCancel := context.WithCancel(context.Background())
	other, otherCancel := context.WithCancel(context.Background())
	defer askedCancel()
	defer otherCancel()
	s.running["7"], s.running["8"] = askedCancel, otherCancel

	s.handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"cancel","params":{"id":7}}`))

	if asked.Err() == nil || other.Err() != nil {
		t.Fatalf("asked cancelled %v, other cancelled %v", asked.Err() != nil, other.Err() != nil)
	}
}

// A run whose id is running already is refused, and the running one keeps its cancel.
func TestASessionRefusesAnIDRunningAlready(t *testing.T) {
	var out bytes.Buffer
	running, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &session{out: &out, running: map[string]context.CancelFunc{"7": cancel}, runCommand: Run}

	s.handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":7,"method":"run","params":{"args":["ls"]}}`))
	s.wg.Wait()

	var answer rpcResponse
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil || answer.Error == nil || answer.Error.Code != rpcInvalidRequest {
		t.Fatalf("answer %s", out.String())
	}
	if s.running["7"] == nil || running.Err() != nil {
		t.Fatal("the running command lost its cancel")
	}
}

// A command that panics answers an internal error; the session and its other commands go on.
func TestASessionAnswersAPanicAndGoesOn(t *testing.T) {
	var out bytes.Buffer
	s := &session{out: &out, running: map[string]context.CancelFunc{}, runCommand: func(_ context.Context, r Request) int {
		if r.Args[0] == "boom" {
			panic("boom")
		}
		return 0
	}}

	s.handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"run","params":{"args":["boom"]}}`))
	s.handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"run","params":{"args":["ls"]}}`))
	s.wg.Wait()

	answers := map[string]rpcResponse{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r rpcResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("answer not JSON: %s", line)
		}
		answers[string(r.ID)] = r
	}
	if e := answers["1"].Error; e == nil || e.Code != rpcInternalError {
		t.Fatalf("panic answered %+v", answers["1"])
	}
	if answers["2"].Error != nil || answers["2"].Result == nil {
		t.Fatalf("the other command: %+v", answers["2"])
	}
}

// A streamed run sends each line of its output as an output notification, all before its answer, which
// only has its exit code.
func TestASessionStreamsTheOutputOfARun(t *testing.T) {
	base, cleanup := testutils.TempDir(t, "vit-session-*")
	t.Cleanup(cleanup)
	var setup bytes.Buffer
	if code := Run(context.Background(), Request{Args: []string{"init", "repo"}, Dir: base, Stdout: &setup, Stderr: &setup}); code != 0 {
		t.Fatalf("init: %s", setup.String())
	}
	in := `{"jsonrpc":"2.0","id":1,"method":"run","params":{"cwd":"` + filepath.Join(base, "repo") + `","args":["--json","ls","nowhere"],"stream":true}}` + "\n"
	var out bytes.Buffer

	Session(context.Background(), strings.NewReader(in), &out)

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var streamed []string
	for _, line := range lines[:len(lines)-1] {
		var n struct {
			Method string       `json:"method"`
			Params outputParams `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &n); err != nil || n.Method != "output" || string(n.Params.ID) != "1" {
			t.Fatalf("not an output notification of run 1: %s", line)
		}
		streamed = append(streamed, n.Params.Stream+": "+n.Params.Line)
	}
	var answer struct {
		ID     json.RawMessage `json:"id"`
		Result map[string]any  `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &answer); err != nil || string(answer.ID) != "1" {
		t.Fatalf("last line is not the answer: %s", lines[len(lines)-1])
	}
	if answer.Result["exit"] != float64(1) || answer.Result["stdout"] != nil {
		t.Fatalf("answer %v: want exit 1 and no output", answer.Result)
	}
	if !slices.ContainsFunc(streamed, func(l string) bool { return strings.HasPrefix(l, "stdout: ") && strings.Contains(l, "PointerNotFound") }) {
		t.Fatalf("the error line was not streamed: %v", streamed)
	}
}

// A last line written without its end of line is streamed too.
func TestASessionStreamsALastLineWithoutEndOfLine(t *testing.T) {
	var out bytes.Buffer
	s := &session{out: &out, running: map[string]context.CancelFunc{}, runCommand: func(_ context.Context, r Request) int {
		_, _ = io.WriteString(r.Stdout, "first\nla")
		_, _ = io.WriteString(r.Stdout, "st")
		return 0
	}}

	s.handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"run","params":{"args":["ls"],"stream":true}}`))
	s.wg.Wait()

	var streamed []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var n struct {
			Params outputParams `json:"params"`
		}
		if json.Unmarshal([]byte(line), &n) == nil && n.Params.Stream == "stdout" {
			streamed = append(streamed, n.Params.Line)
		}
	}
	if !slices.Equal(streamed, []string{"first", "last"}) {
		t.Fatalf("streamed %q", streamed)
	}
}

// A run without id could not be answered: it is refused, and nothing runs.
func TestASessionRefusesARunWithoutID(t *testing.T) {
	var out bytes.Buffer
	ran := false
	s := &session{out: &out, running: map[string]context.CancelFunc{}, runCommand: func(context.Context, Request) int {
		ran = true
		return 0
	}}

	s.handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"run","params":{"args":["ls"]}}`))
	s.wg.Wait()

	var answer rpcResponse
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil || answer.Error == nil || answer.Error.Code != rpcInvalidRequest || ran {
		t.Fatalf("answer %s, ran %v", out.String(), ran)
	}
}

// A subscription of a session is sent a changed notification for each change written to what it follows,
// here a branch made by the session itself.
func TestASessionNotifiesTheChangesItsSubscriptionsFollow(t *testing.T) {
	base, cleanup := testutils.TempDir(t, "vit-session-*")
	t.Cleanup(cleanup)
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "anim.ma"), []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}
	var setup bytes.Buffer
	for _, args := range [][]string{{"init", "repo"}, {"add", "repo/shot/sh010/anim", "src"}} {
		if code := Run(context.Background(), Request{Args: args, Dir: base, Stdout: &setup, Stderr: &setup}); code != 0 {
			t.Fatalf("%v: %s", args, setup.String())
		}
	}
	repo := filepath.Join(base, "repo")
	in := `{"jsonrpc":"2.0","id":1,"method":"subscribe","params":{"cwd":"` + repo + `","paths":["shot"]}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"run","params":{"cwd":"` + repo + `","args":["branch","add","shot/sh010/anim@branch=base","wip"]}}` + "\n"
	var out bytes.Buffer

	Session(context.Background(), strings.NewReader(in), &out)

	var changed []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var n struct {
			Method string `json:"method"`
			Params struct {
				Subscription int    `json:"subscription"`
				Asset        string `json:"asset"`
				Command      string `json:"command"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &n) == nil && n.Method == "changed" {
			changed = append(changed, fmt.Sprintf("%d %s %s", n.Params.Subscription, n.Params.Asset, n.Params.Command))
		}
	}
	if !slices.Contains(changed, "1 shot/sh010/anim branch") {
		t.Fatalf("changed notifications %q in %s", changed, out.String())
	}
}
