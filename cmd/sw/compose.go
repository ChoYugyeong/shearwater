package main

// `sw compose serve` puts Shearwater's operation protocol in front of one
// existing Docker Compose project. The operator keeps docker access and the
// admin token; an AI agent receives only a `sw task` delegation for one service
// and must still stop for the operator's approval of each exact plan.
import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"
	"time"

	"shearwater/internal/api"
	"shearwater/internal/apis"
	"shearwater/internal/compose"
	"shearwater/internal/operation"
	"shearwater/internal/pki"
	"shearwater/internal/store"
)

type fileList []string

func (f *fileList) String() string     { return strings.Join(*f, ",") }
func (f *fileList) Set(v string) error { *f = append(*f, v); return nil }

// defaultDockerSocket follows DOCKER_HOST when it names a Unix socket and
// falls back to Docker Desktop's per-user socket when the system one is absent.
func defaultDockerSocket(home string) string {
	if path, ok := strings.CutPrefix(os.Getenv("DOCKER_HOST"), "unix://"); ok && path != "" {
		return path
	}
	const system = "/var/run/docker.sock"
	if _, err := os.Stat(system); err != nil {
		if desktop := filepath.Join(home, ".docker", "run", "docker.sock"); home != "" {
			if _, err := os.Stat(desktop); err == nil {
				return desktop
			}
		}
	}
	return system
}

func composeServeHint(configDir, listen, project string) string {
	return fmt.Sprintf("operator, in another terminal: sw task create --name SERVICE --port PORT --allow update,recover --out NEW_DIR\n"+
		"  (sw task finds this server by itself; with several servers add --listen %s, from another account also --config-dir %s -n %s)\n", listen, configDir, project)
}

func runCompose(args []string, out io.Writer) error {
	const composeUsage = "usage: sw compose serve --file compose.yaml --project NAME [flags]\n"
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		_, err := io.WriteString(out, composeUsage)
		return err
	}
	if len(args) == 0 || args[0] != "serve" {
		return fmt.Errorf("%s", strings.TrimSpace(composeUsage))
	}
	fs := flag.NewFlagSet("compose serve", flag.ContinueOnError)
	var files fileList
	fs.Var(&files, "file", "compose file; repeat in the same order as docker compose -f")
	project := fs.String("project", "", "compose project name; delegations use it as the namespace")
	home, _ := os.UserHomeDir()
	configDir := fs.String("config-dir", filepath.Join(home, ".config", "shearwater-compose"), "operator credentials: CA, server certificate and admin token")
	dataDir := fs.String("data-dir", filepath.Join(home, ".local", "state", "shearwater-compose"), "operation ledger and override files")
	listen := fs.String("listen", "127.0.0.1:16444", "local HTTPS address for sw task and agents")
	socket := fs.String("docker-socket", defaultDockerSocket(home), "Docker Engine API socket")
	replicaChecks := fs.String("replica-checks", "auto", "how new containers are checked: direct (each container's address), published (the published host port; one replica only), or auto (published on Docker Desktop and outside Linux)")
	command := fs.String("compose-command", "docker compose", "compose command to run")
	timeout := fs.Duration("up-timeout", 5*time.Minute, "limit for one docker compose up, including an image pull")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected compose arguments")
	}
	if *timeout <= 0 {
		return fmt.Errorf("--up-timeout must be greater than zero")
	}
	if len(files) == 0 || !apis.IsDNS1123Label(*project) {
		return fmt.Errorf("give at least one --file and a --project that is a lowercase DNS label")
	}
	if err := localListen(*listen); err != nil {
		return err
	}
	for i, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return err
		}
		if _, err = os.Stat(abs); err != nil {
			return err
		}
		files[i] = abs
	}
	parts := strings.Fields(*command)
	if len(parts) == 0 {
		return fmt.Errorf("--compose-command is empty")
	}
	for _, dir := range []string{*configDir, *dataDir} {
		if err := privateDir(dir, true); err != nil {
			return err
		}
	}
	lock, err := fileLock(*dataDir, "ledger.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	st, err := store.Open(filepath.Join(*dataDir, "ledger.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	if err = st.InitOperations(); err != nil {
		return err
	}
	mat, err := pki.Ensure(*configDir)
	if err != nil {
		return err
	}
	backend := &compose.Backend{
		Project:  *project,
		Files:    files,
		StateDir: filepath.Join(*dataDir, "compose"),
		Docker:   compose.NewEngine(*socket),
		Run:      compose.CLI(parts, filepath.Dir(files[0]), []string{"DOCKER_HOST=unix://" + *socket}),
		Timeout:  *timeout,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch *replicaChecks {
	case "direct":
	case "published":
		backend.ViaPublished = true
	case "auto":
		backend.ViaPublished = goruntime.GOOS != "linux"
		if !backend.ViaPublished {
			probe, cancel := context.WithTimeout(ctx, 10*time.Second)
			hidden, err := compose.NewEngine(*socket).HidesContainers(probe)
			cancel()
			if err != nil {
				return fmt.Errorf("ask Docker at %s: %w", *socket, err)
			}
			backend.ViaPublished = hidden
		}
	default:
		return fmt.Errorf("--replica-checks must be auto, direct or published")
	}
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	services, err := backend.Check(check)
	cancel()
	if err != nil {
		return fmt.Errorf("read compose project: %w", err)
	}
	srv := &api.Server{Store: st, Token: mat.Token, Operations: backend}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("%w (is another sw compose serve running? --listen picks another address)", err)
	}
	defer ln.Close()
	if forget, err := recordServing(composeServing{Config: *configDir, Listen: *listen, Project: *project}); err != nil {
		fmt.Fprintf(out, "sw compose serve: could not remember this server for sw task (%v); pass --config-dir and --listen there\n", err)
	} else {
		defer forget()
	}
	hs := &http.Server{
		Handler:           operationsOnly(srv),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{mat.Server}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	fmt.Fprintf(out, "sw compose serve: project %s (services: %s) on https://%s\n", *project, strings.Join(services, ", "), *listen)
	if backend.ViaPublished {
		fmt.Fprintln(out, "sw compose serve: container addresses are not reachable from this host, so checks go through published host ports (one replica per service)")
	}
	io.WriteString(out, composeServeHint(*configDir, *listen, *project))
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hs.Shutdown(shutdown)
	}()
	if err = hs.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// operationsOnly exposes the operation API and health checks. This server
// has no Kubernetes objects, so every other path is refused.
// composeLeasePath lets sw lease list and release reach the app leases that
// delegated operations keep in the Compose ledger: listing a namespace's
// leases, and reading or replacing one app lease. Nothing else of the
// Kubernetes API is served.
func composeLeasePath(method, p string) bool {
	rest, ok := strings.CutPrefix(p, "/apis/coordination.k8s.io/v1/namespaces/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	switch {
	case len(parts) == 2 && parts[0] != "" && parts[1] == "leases":
		return method == http.MethodGet
	case len(parts) == 3 && parts[0] != "" && parts[1] == "leases" && strings.HasPrefix(parts[2], "shearwater-app-"):
		return method == http.MethodGet || method == http.MethodPut
	}
	return false
}

func operationsOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/healthz" || p == "/readyz" || p == "/livez" || p == operation.Prefix || strings.HasPrefix(p, operation.Prefix+"/") ||
			composeLeasePath(r.Method, p) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"code":"NOT_FOUND","message":"sw compose serve only serves `+operation.Prefix+`"}`+"\n")
	})
}
