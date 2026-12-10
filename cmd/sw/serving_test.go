package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"shearwater/internal/operation"
)

func servingFlags(args ...string) (*flag.FlagSet, *string, *string) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	config := fs.String("config-dir", defaultConfigDir, "")
	listen := fs.String("listen", defaultListen, "")
	fs.Parse(args)
	return fs, config, listen
}

func TestSavedClientFindsTheRunningComposeServer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alive := map[string]bool{}
	old := answering
	answering = func(listen string) bool { return alive[listen] }
	t.Cleanup(func() { answering = old })

	fs, config, listen := servingFlags()
	if err := savedClient(fs, config, listen); err != nil || *config != defaultConfigDir || *listen != defaultListen {
		t.Fatalf("without a record the server defaults stay: %v %s %s", err, *config, *listen)
	}
	forgetA, err := recordServing(composeServing{Config: "/home/op/a", Listen: "127.0.0.1:16444", Project: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	// A record whose server does not answer (a crash) is ignored.
	fs, config, listen = servingFlags()
	if err = savedClient(fs, config, listen); err != nil || *listen != defaultListen {
		t.Fatalf("dead record used: %v %s", err, *listen)
	}
	alive["127.0.0.1:16444"] = true
	fs, config, listen = servingFlags()
	if err = savedClient(fs, config, listen); err != nil || *config != "/home/op/a" || *listen != "127.0.0.1:16444" {
		t.Fatalf("running server not found: %v %s %s", err, *config, *listen)
	}
	// An explicit --config-dir is never replaced.
	fs, config, listen = servingFlags("--config-dir=/x")
	if err = savedClient(fs, config, listen); err != nil || *config != "/x" || *listen != defaultListen {
		t.Fatalf("explicit flag replaced: %v %s %s", err, *config, *listen)
	}
	if _, err = recordServing(composeServing{Config: "/home/op/b", Listen: "127.0.0.1:16445", Project: "blog"}); err != nil {
		t.Fatal(err)
	}
	alive["127.0.0.1:16445"] = true
	fs, config, listen = servingFlags()
	if err = savedClient(fs, config, listen); err == nil || !strings.Contains(err.Error(), "blog (--listen 127.0.0.1:16445)") {
		t.Fatalf("two servers must ask for --listen: %v", err)
	}
	fs, config, listen = servingFlags("--listen=127.0.0.1:16445")
	if err = savedClient(fs, config, listen); err != nil || *config != "/home/op/b" {
		t.Fatalf("--listen alone must pick its server: %v %s", err, *config)
	}
	forgetA()
	if _, ok := servingAt("127.0.0.1:16444"); ok {
		t.Fatal("record left after the server stopped")
	}
}

func TestTaskApproveReviewsInTheTerminalAndRemembersTheLastTask(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, listen, _ := taskTestServer(t)
	outDir := filepath.Join(dir, "agent")
	conn := []string{"--config-dir=" + dir, "--listen=" + listen}
	if e := runTask(append([]string{"create", "--name=web", "--image=nginx:alpine", "--port=80", "--allow=deploy", "--out=" + outDir}, conn...), io.Discard); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(outDir, "work.json")
	o := mcpOptions{Write: true, Workflow: &workflowSession{Path: file}}
	if e := initWorkflow(&o); e != nil {
		t.Fatal(e)
	}
	plan, e := mcpCall(o, "sw_workflow", json.RawMessage(`{"action":"deploy"}`))
	if e != nil {
		t.Fatal(e)
	}
	var p operation.Result
	if e = json.Unmarshal([]byte(plan), &p); e != nil || p.Plan == "" {
		t.Fatal(e, plan)
	}
	oldIn, oldTerm := taskIn, taskTerminal
	t.Cleanup(func() { taskIn, taskTerminal = oldIn, oldTerm })

	// No --id: the task created above is used. Not a terminal: no approval.
	taskTerminal = func() bool { return false }
	if e = runTask(append([]string{"approve"}, conn...), io.Discard); e == nil || !strings.Contains(e.Error(), "--confirm") {
		t.Fatalf("approval without a terminal or hash: %v", e)
	}
	taskTerminal = func() bool { return true }
	var out bytes.Buffer
	taskIn = strings.NewReader("y\n")
	if e = runTask(append([]string{"approve"}, conn...), &out); e == nil || !strings.Contains(e.Error(), "not approved") {
		t.Fatalf("anything but yes must not approve: %v", e)
	}
	if !strings.Contains(out.String(), p.Plan) || !strings.Contains(out.String(), "nginx:alpine") {
		t.Fatalf("the plan was not shown before asking: %s", out.String())
	}
	var status bytes.Buffer
	if e = runTask(append([]string{"status"}, conn...), &status); e != nil || !strings.Contains(status.String(), `"approved":false`) {
		t.Fatalf("declined plan changed state: %v %s", e, status.String())
	}
	taskIn = strings.NewReader("yes\n")
	if e = runTask(append([]string{"approve"}, conn...), io.Discard); e != nil {
		t.Fatal(e)
	}
	status.Reset()
	if e = runTask(append([]string{"status"}, conn...), &status); e != nil || !strings.Contains(status.String(), `"approved":true`) {
		t.Fatalf("approved plan not recorded: %v %s", e, status.String())
	}
}
