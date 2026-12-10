// sw is the single Shearwater binary.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"shearwater/internal/api"
	"shearwater/internal/pki"
)

const usage = `sw - Shearwater ` + api.Version + `

  sw up          check the host and start the server in the background
  sw down        stop the server; --all also stops Pods and removes its network
  sw status      show server, node and Pod health
  sw tree        show how workloads, Pods and Services are related
  sw doctor      diagnose the host and the local server
  sw get         list resources or inspect TYPE/NAME (--full for JSON)
  sw logs        read current or previous Pod container logs
  sw events      show recent events, optionally for one object's UID
  sw changes     show what changed since a revision and who changed it
  sw why         explain a Pod's state with events and bounded log excerpts
  sw observe     read bounded, structured workload facts for agents
  sw verify      check readiness of an exact resource UID and generation
  sw capabilities show supported agent operations and their limits
  sw server      run the API server in the foreground
  sw kubeconfig  print a kubeconfig for kubectl
  sw ha          show HA status, promote a standby or run the witness
  sw node        print a join command, list or remove the servers of this cluster
  sw join        make this server a worker of a cluster (run the command sw node token prints)
  sw user        add, list, remove users or rotate their tokens
  sw agent       create, list or remove an AI agent identity with kubeconfig, MCP config and skill
  sw version     print the version
  sw service     render/install/manage an automatic systemd service
  sw backup      snapshot the database and credentials, optionally cold volumes
  sw restore     verify a backup and restore into a new directory
  sw plan        prepare a reviewed deployment plan
  sw app-plan    plan creating a web app, changing its image, or scaling it
  sw approve     approve the exact plan hash locally
  sw apply       execute an approved plan, checking for concurrent changes
  sw mcp         serve diagnostics and optional reviewed deployment over stdio
  sw chat        talk through the shared tools using Qwen/Ollama or DeepSeek
  sw connect     check an app connection and create its private AI workflow
  sw setup       check/start a local server and prepare a normal user's credentials
  sw workflow    review/approve/resume the saved app workflow without copying connection flags
  sw lease       list app leases or release an app held by a task
  sw task        delegate one app, approve server plans, inspect evidence, or resume with a new token
  sw demo        watch an agent update, break and recover a throwaway Compose app (needs Docker)
  sw compose     serve the same delegated operations for an existing Docker Compose project
  sw edge        publish Services on the host's ports 80/443 by host name with automatic HTTPS

Run "sw COMMAND -h" for the flags of a command.
`

const (
	defaultListen    = "127.0.0.1:6443"
	defaultDataDir   = "/var/lib/shearwater"
	defaultConfigDir = "/etc/shearwater"
	defaultLogDir    = "/var/log/shearwater"
	defaultRunDir    = "/run/shearwater"
	defaultSocket    = "/run/containerd/containerd.sock"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "up":
		err = runUp(args)
	case "supervise":
		err = runSupervise(args)
	case "service":
		err = runService(args, os.Stdout)
	case "backup":
		err = runBackup(args, os.Stdout)
	case "restore":
		err = runRestore(args, os.Stdout)
	case "plan", "approve", "apply":
		err = runPlanCommand(cmd, args, os.Stdout)
	case "app-plan":
		err = runAppPlan(args, os.Stdout)
	case "mcp":
		err = runMCP(args, os.Stdin, os.Stdout)
	case "chat":
		err = runChat(args, os.Stdin, os.Stdout)
	case "connect":
		err = runConnect(args, os.Stdout)
	case "setup":
		err = runSetup(args, os.Stdout)
	case "receive-client":
		err = receiveClient(args, os.Stdin, os.Stdout)
	case "workflow":
		err = runWorkflow(args, os.Stdout)
	case "lease":
		err = runLease(args, os.Stdout)
	case "task":
		err = runTask(args, os.Stdout)
	case "compose":
		err = runCompose(args, os.Stdout)
	case "demo":
		err = runDemo(args, os.Stdout)
	case "edge":
		err = runEdge(args, os.Stdout)
	case "down":
		err = runDown(args)
	case "status":
		err = runStatus(args)
	case "tree":
		err = runTree(args)
	case "doctor":
		err = runDoctor(args)
	case "changes":
		err = runChanges(args, os.Stdout)
	case "get", "logs", "events", "why":
		err = runDiagnostic(cmd, args, os.Stdout)
	case "observe", "verify", "capabilities":
		err = runObserveCommand(cmd, args, os.Stdout)
	case "server":
		err = runServer(args)
	case "kubeconfig":
		err = runKubeconfig(args)
	case "ha":
		err = runHA(args, os.Stdout)
	case "node":
		err = runNode(args)
	case "join":
		err = runJoin(args)
	case "user":
		err = runUser(args)
	case "agent":
		err = runAgent(args, os.Stdout)
	case "version", "--version":
		fmt.Println("sw " + api.Version + " (Kubernetes API " + api.GitVersion + ")")
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "sw: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "sw:", err)
		os.Exit(1)
	}
}

func runKubeconfig(args []string) error {
	fs := flag.NewFlagSet("sw kubeconfig", flag.ExitOnError)
	configDir := fs.String("config-dir", defaultConfigDir, "directory with the certificates and the admin token")
	server := fs.String("server", "https://"+defaultListen, "address kubectl should connect to")
	fs.Parse(args)
	mat, err := pki.Load(*configDir)
	if err != nil {
		return err
	}
	fmt.Print(pki.Kubeconfig(mat, *server))
	return nil
}
