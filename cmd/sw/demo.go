package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"shearwater/internal/operation"
)

// sw demo shows the delegated update flow on this machine in about a minute:
// a throwaway Compose project, a real `sw compose serve` in front of it, and
// a scripted agent that calls the same MCP tool an AI client would get.
// Nothing outside a temporary directory and the Compose project is touched.

// Public images pinned by digest (multi-architecture indexes), fetched from
// a mirror without pull limits. v1 and v2 both serve "Welcome to nginx!";
// the third answers HTTP 200 with a different page, the kind of wrong
// release a status code alone does not catch.
const (
	demoV1     = "mirror.gcr.io/library/nginx@sha256:65645c7bb6a0661892a8b03b89d0743208a18dd2f3f17a54ef4b76fb8e2f2a10" // nginx 1.27
	demoV2     = "mirror.gcr.io/library/nginx@sha256:a8b39bd9cf0f83869a2162827a0caf6137ddf759d50a171451b335cecc87d236" // nginx 1.28
	demoWrong  = "mirror.gcr.io/library/httpd@sha256:a974601d1fc8ff8bb5e4e0dd5533b059d87ff42888ec95706638710958f61f8e" // Apache httpd 2.4
	demoExpect = "Welcome to nginx"
	demoUsage  = "usage: sw demo [--port 18080] [--listen 127.0.0.1:16454] [--project swdemo] [--replica-checks auto|direct|published] [--keep]\n"
)

type demo struct {
	out              io.Writer
	dir, composeFile string
	config, listen   string
	project          string
	port             int
	operation        string
	agent            mcpOptions
	tool             string
	started          time.Time
}

func (d *demo) say(format string, a ...any) { fmt.Fprintf(d.out, format+"\n", a...) }

func (d *demo) step(title string) {
	fmt.Fprintf(d.out, "\n[%4.0fs] %s\n", time.Since(d.started).Seconds(), title)
}

func (d *demo) docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if err != nil {
		if len(text) > 600 {
			text = text[len(text)-600:]
		}
		return text, fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, text)
	}
	return text, nil
}

func (d *demo) compose(ctx context.Context, args ...string) (string, error) {
	return d.docker(ctx, append([]string{"compose", "-f", d.composeFile, "-p", d.project}, args...)...)
}

// page fetches what a visitor of the demo app sees.
func (d *demo) page() (int, string) {
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", d.port))
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	body := string(b)
	// Show the page by its heading or title, not as markup, with the
	// server software so the release behind the port is visible.
	for _, tag := range []string{"h1", "title"} {
		if _, rest, ok := strings.Cut(body, "<"+tag+">"); ok {
			body, _, _ = strings.Cut(rest, "</"+tag+">")
			break
		}
	}
	body = strings.Join(strings.Fields(body), " ")
	if len(body) > 80 {
		body = body[:80]
	}
	if server := resp.Header.Get("Server"); server != "" {
		body += " (" + server + ")"
	}
	return resp.StatusCode, body
}

func (d *demo) operatorArgs(action string, extra ...string) []string {
	return append([]string{action, "--config-dir=" + d.config, "--listen=" + d.listen, "--id=" + d.operation}, extra...)
}

func (d *demo) operatorCall(action string, extra ...string) (operation.Result, error) {
	var buf bytes.Buffer
	var r operation.Result
	if err := runTask(d.operatorArgs(action, extra...), &buf); err != nil {
		return r, err
	}
	return r, json.Unmarshal(buf.Bytes(), &r)
}

// ask is the agent's side: one call of the delegated MCP tool.
func (d *demo) ask(arguments map[string]string) (operation.Result, error) {
	raw, _ := json.Marshal(arguments)
	d.say("  agent    -> %s %s", d.tool, raw)
	var r operation.Result
	text, err := mcpCall(d.agent, d.tool, raw)
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal([]byte(text), &r); err != nil {
		return r, fmt.Errorf("unexpected tool answer: %.300s", text)
	}
	d.say("  server   <- state=%s applied=%t", r.State, r.Applied)
	return r, nil
}

// approve is the operator's side: review the plan, then approve its hash.
func (d *demo) approve(plan string) error {
	review, err := d.operatorCall("review")
	if err != nil {
		return err
	}
	if review.Plan != plan || review.Review == nil {
		return fmt.Errorf("the plan under review (%s) is not the one the agent got (%s)", review.Plan, plan)
	}
	d.say("  operator -> sw task review: %s", demoPlanLine(review.Review))
	if _, err = d.operatorCall("approve", "--confirm="+plan); err != nil {
		return err
	}
	d.say("  operator -> sw task approve --confirm=%s", plan)
	return nil
}

func demoPlanLine(p *operation.Plan) string {
	short := func(s string) string {
		if repo, digest, ok := strings.Cut(s, "@sha256:"); ok && len(digest) > 12 {
			return repo[strings.LastIndex(repo, "/")+1:] + "@" + digest[:12]
		}
		return s
	}
	return fmt.Sprintf("%s %s -> %s", p.Action, short(p.BeforeImage), short(p.Image))
}

func runDemo(args []string, out io.Writer) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, err := io.WriteString(out, demoUsage)
		return err
	}
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	port := fs.Int("port", 18080, "host port for the demo web app")
	listen := fs.String("listen", "127.0.0.1:16454", "local HTTPS address of the demo's sw compose serve")
	project := fs.String("project", "swdemo", "Compose project name for the demo")
	keep := fs.Bool("keep", false, "leave the demo running so you can attach your own agent")
	replicaChecks := fs.String("replica-checks", "auto", "passed to sw compose serve: auto, direct or published")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *port < 1 || *port > 65535 {
		return errors.New(strings.TrimSpace(demoUsage))
	}
	if err := localListen(*listen); err != nil {
		return err
	}
	d := &demo{out: out, listen: *listen, project: *project, port: *port, started: time.Now()}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Preconditions, before anything is created.
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("sw demo needs Docker with the compose plugin (docker compose); install Docker Engine or Docker Desktop first")
	}
	check, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err := d.docker(check, "compose", "version")
	if err == nil {
		_, err = d.docker(check, "info", "--format", "{{.ServerVersion}}")
	}
	cancel()
	if err != nil {
		return fmt.Errorf("sw demo needs a running Docker with the compose plugin: %w", err)
	}
	for _, addr := range []string{fmt.Sprintf("127.0.0.1:%d", *port), *listen} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s is in use; pick another with --port or --listen", addr)
		}
		ln.Close()
	}
	check, cancel = context.WithTimeout(ctx, 20*time.Second)
	left, _ := d.docker(check, "ps", "-aq", "--filter", "label=com.docker.compose.project="+*project)
	cancel()
	if left != "" {
		return fmt.Errorf("containers of a Compose project named %s already exist; remove them with `docker compose -p %s down` or pick another --project", *project, *project)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if d.dir, err = os.MkdirTemp("", "sw-demo-"); err != nil {
		return err
	}
	d.config, d.composeFile = filepath.Join(d.dir, "operator"), filepath.Join(d.dir, "compose.yaml")

	var server *exec.Cmd
	cleanup := func() {
		if server != nil && server.Process != nil {
			server.Process.Signal(syscall.SIGTERM)
			done := make(chan struct{})
			go func() { server.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				server.Process.Kill()
			}
		}
		down, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		d.compose(down, "down", "--remove-orphans")
		cancel()
		os.RemoveAll(d.dir)
	}
	kept := false
	defer func() {
		if !kept {
			d.say("\ncleaning up: stopping the demo server, removing the Compose project and %s", d.dir)
			cleanup()
		}
	}()

	d.say("sw demo: an AI agent updates a web app; the server decides when it may say \"done\".")
	d.say("Everything lives in %s and the Compose project %q.", d.dir, *project)

	d.step("1/6 Start an ordinary Compose app (nginx 1.27) on http://127.0.0.1:" + fmt.Sprint(*port))
	compose := fmt.Sprintf("services:\n  web:\n    image: %s\n    ports: [\"127.0.0.1:%d:80\"]\n", demoV1, *port)
	if err = os.WriteFile(d.composeFile, []byte(compose), 0o600); err != nil {
		return err
	}
	d.say("  pulling three small public images (first run only) ...")
	for _, image := range []string{demoV1, demoV2, demoWrong} {
		pull, cancel := context.WithTimeout(ctx, 10*time.Minute)
		_, err = d.docker(pull, "pull", "-q", image)
		cancel()
		if err != nil {
			return err
		}
	}
	up, cancel := context.WithTimeout(ctx, 5*time.Minute)
	_, err = d.compose(up, "up", "-d", "--wait")
	cancel()
	if err != nil {
		return err
	}
	status, body := 0, ""
	for i := 0; i < 50 && status != 200; i++ {
		if status, body = d.page(); status != 200 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if status != 200 || !strings.Contains(body, demoExpect) {
		return fmt.Errorf("the demo app did not come up on port %d: %d %.120s", *port, status, body)
	}
	d.say("  visitor  <- HTTP %d %q", status, body)

	d.step("2/6 Put Shearwater in front of it and delegate one service to the agent")
	logFile, err := os.Create(filepath.Join(d.dir, "server.log"))
	if err != nil {
		return err
	}
	defer logFile.Close()
	server = exec.Command(self, "compose", "serve", "--file", d.composeFile, "--project", *project, "--listen", *listen,
		"--config-dir", d.config, "--data-dir", filepath.Join(d.dir, "state"), "--replica-checks", *replicaChecks)
	server.Stdout, server.Stderr = logFile, logFile
	if err = server.Start(); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- server.Wait() }()
	for ready := false; !ready; {
		select {
		case <-exited:
			server = nil
			log, _ := os.ReadFile(logFile.Name())
			return fmt.Errorf("sw compose serve stopped: %.600s", strings.TrimSpace(string(log)))
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
			if _, statErr := os.Stat(filepath.Join(d.config, "ca.crt")); statErr == nil && answering(*listen) {
				ready = true
			}
		}
		if time.Since(d.started) > 15*time.Minute {
			return errors.New("sw compose serve did not answer")
		}
	}
	d.say("  operator -> sw compose serve --file compose.yaml --project %s", *project)
	handoff := filepath.Join(d.dir, "handoff", "web")
	var grant bytes.Buffer
	create := []string{"create", "--config-dir=" + d.config, "--listen=" + *listen, "-n", *project, "--name=web", "--port=80",
		"--allow=update,recover", "--expect-body=" + demoExpect, "--out=" + handoff, "--ttl=1h"}
	if err = runTask(create, &grant); err != nil {
		return err
	}
	var created struct{ Operation, Workflow string }
	if err = json.Unmarshal(grant.Bytes(), &created); err != nil || created.Operation == "" {
		return fmt.Errorf("unexpected sw task create answer: %.300s", grant.String())
	}
	d.operation = created.Operation
	d.say("  operator -> sw task create --name web --port 80 --allow update,recover --expect-body %q", demoExpect)
	d.say("  The agent gets a token for this one service: no Docker socket, no operator token, no approve.")
	d.agent = mcpOptions{Write: true, Workflow: &workflowSession{Path: created.Workflow}}
	if err = initWorkflow(&d.agent); err != nil {
		return err
	}
	w, err := loadWorkflow(created.Workflow)
	if err != nil {
		return err
	}
	d.tool = delegatedTools(w, true)[0].Name

	d.step("3/6 The agent asks to update to nginx 1.28: it has to wait for approval")
	r, err := d.ask(map[string]string{"action": "update", "image": demoV2})
	if err != nil {
		return err
	}
	if r.State != "awaiting_approval" || r.Applied {
		return fmt.Errorf("expected awaiting_approval before anything changes, got %s", r.State)
	}
	early, earlyErr := d.ask(map[string]string{"action": "continue"})
	if earlyErr == nil && early.Applied {
		return errors.New("continue ran without approval")
	}
	d.say("  The agent tried to continue without approval: refused, nothing changed.")
	if err = d.approve(r.Plan); err != nil {
		return err
	}
	if r, err = d.ask(map[string]string{"action": "continue"}); err != nil {
		return err
	}
	if r.State != "healthy" {
		return fmt.Errorf("the approved update did not verify: %s %v", r.State, r.Facts)
	}
	status, body = d.page()
	d.say("  visitor  <- HTTP %d %q", status, body)
	d.say("  \"healthy\" came from the server after it fetched the page itself, not from the agent.")

	d.step("4/6 The agent proposes a wrong image that still answers HTTP 200")
	if r, err = d.ask(map[string]string{"action": "update", "image": demoWrong}); err != nil {
		return err
	}
	if err = d.approve(r.Plan); err != nil {
		return err
	}
	if r, err = d.ask(map[string]string{"action": "continue"}); err != nil {
		return err
	}
	status, body = d.page()
	d.say("  visitor  <- HTTP %d %q", status, body)
	if r.State == "healthy" || r.State != "http_failed" {
		return fmt.Errorf("a page without the expected text must be http_failed, got %s", r.State)
	}
	for _, fact := range r.Facts {
		if strings.HasPrefix(fact, "check ") {
			d.say("  server   <- %s", fact)
		}
	}
	d.say("  A status-code check would pass here. The agent cannot report this deploy as done.")

	d.step("5/6 Recover: back to the last image that passed its check")
	if r, err = d.ask(map[string]string{"action": "recover"}); err != nil {
		return err
	}
	if err = d.approve(r.Plan); err != nil {
		return err
	}
	if r, err = d.ask(map[string]string{"action": "continue"}); err != nil {
		return err
	}
	status, body = d.page()
	d.say("  visitor  <- HTTP %d %q", status, body)
	if r.State != "healthy" || !strings.Contains(body, demoExpect) {
		return fmt.Errorf("recovery did not return to the verified image: %s", r.State)
	}

	d.step("6/6 The proof the server kept")
	var evidence bytes.Buffer
	if err = runTask(d.operatorArgs("evidence"), &evidence); err != nil {
		return err
	}
	var ev struct {
		HTTP json.RawMessage `json:"http"`
	}
	json.Unmarshal(evidence.Bytes(), &ev)
	d.say("  operator -> sw task evidence: %.400s", strings.TrimSpace(string(ev.HTTP)))

	d.say("\nDone in %.0f s. The agent here was a script calling the MCP tool %q;", time.Since(d.started).Seconds(), d.tool)
	d.say("a real client (Claude Code, Codex, Gemini CLI, ...) gets the same tool with:")
	d.say("  sw mcp --workflow=WORK_JSON --allow-write")
	if *keep {
		kept = true
		d.say("\n--keep: the demo is still running.")
		d.say("  attach your agent:  %s mcp --workflow=%s --allow-write", self, created.Workflow)
		d.say("  approve its plans:  %s task approve --config-dir %s --listen %s --id %s", self, d.config, *listen, d.operation)
		d.say("  remove everything:  kill %d; docker compose -p %s down; rm -r %s", server.Process.Pid, *project, d.dir)
		return nil
	}
	d.say("Next: put it in front of your own Compose project with `sw compose serve --file compose.yaml --project NAME`.")
	return nil
}
