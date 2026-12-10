//go:build !linux

package main

import (
	"context"
	"fmt"
	"io"
	"runtime"
)

// The server and the commands that manage it on its own host program
// containerd and the Linux kernel. On other systems sw is a client: it talks
// to a Shearwater server over HTTPS, or to Docker Compose on this machine.

func linuxOnly(command string) error {
	return fmt.Errorf("sw %s manages the Shearwater runtime on its own host and needs Linux (this is %s); "+
		"here you can use sw demo, sw compose serve, sw task and sw mcp, or connect to a Linux server", command, runtime.GOOS)
}

func runUp([]string) error                 { return linuxOnly("up") }
func runDown([]string) error               { return linuxOnly("down") }
func runSupervise([]string) error          { return linuxOnly("supervise") }
func runServer([]string) error             { return linuxOnly("server") }
func runDoctor([]string) error             { return linuxOnly("doctor") }
func runNode([]string) error               { return linuxOnly("node") }
func runJoin([]string) error               { return linuxOnly("join") }
func runService([]string, io.Writer) error { return linuxOnly("service") }
func runBackup([]string, io.Writer) error  { return linuxOnly("backup") }
func runRestore([]string, io.Writer) error { return linuxOnly("restore") }
func runHA([]string, io.Writer) error      { return linuxOnly("ha") }

type hostCheck struct {
	name, hint string
	err        error
}

func hostChecks(context.Context, opsOptions) []hostCheck {
	return []hostCheck{{name: "Linux host", hint: "run sw setup on the Linux server", err: linuxOnly("setup")}}
}

func runUser([]string) error             { return linuxOnly("user") }
func runAgent([]string, io.Writer) error { return linuxOnly("agent") }
