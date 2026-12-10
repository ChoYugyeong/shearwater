package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A running `sw compose serve` leaves a small record in the operator's home
// so that sw task finds it without repeating --config-dir and --listen. The
// record holds paths only; the credentials stay in the config directory.
type composeServing struct {
	Format  string `json:"format"`
	Config  string `json:"configDir"`
	Listen  string `json:"listen"`
	Project string `json:"project"`
	PID     int    `json:"pid"`
}

const servingFormat = "shearwater.compose-serving/v1"

func servingDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "shearwater", "compose-serving"), nil
}

func servingFile(dir, listen string) string {
	return filepath.Join(dir, strings.NewReplacer(":", "_", "[", "", "]", "").Replace(listen)+".json")
}

// recordServing writes the record and returns a function that removes it
// when this server stops. A record left by a crash is ignored later because
// nothing answers on its address.
func recordServing(s composeServing) (func(), error) {
	dir, err := servingDir()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, err
	}
	if err = privateDir(dir, true); err != nil {
		return nil, err
	}
	s.Format, s.PID = servingFormat, os.Getpid()
	file := servingFile(dir, s.Listen)
	if err = atomicJSON(file, s); err != nil {
		return nil, err
	}
	return func() {
		var cur composeServing
		if readPrivateJSON(file, &cur) == nil && cur.PID == s.PID {
			os.Remove(file)
		}
	}, nil
}

// answering reports whether something accepts connections on listen.
var answering = func(listen string) bool {
	c, err := net.DialTimeout("tcp", listen, 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// liveServing lists the records of this user's compose servers that answer.
func liveServing() []composeServing {
	dir, err := servingDir()
	if err != nil {
		return nil
	}
	names, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(names)
	var out []composeServing
	for _, name := range names {
		var s composeServing
		if readPrivateJSON(name, &s) != nil || s.Format != servingFormat || !filepath.IsAbs(s.Config) ||
			localListen(s.Listen) != nil || servingFile(dir, s.Listen) != name {
			continue
		}
		if answering(s.Listen) {
			out = append(out, s)
		}
	}
	return out
}

// servingAt returns the record of the compose server on listen, if any.
func servingAt(listen string) (composeServing, bool) {
	for _, s := range liveServing() {
		if s.Listen == listen {
			return s, true
		}
	}
	return composeServing{}, false
}

// onlyServing returns the one running compose server, nothing when there is
// none, and an error naming them when the choice is not obvious.
func onlyServing() (composeServing, bool, error) {
	live := liveServing()
	switch len(live) {
	case 0:
		return composeServing{}, false, nil
	case 1:
		return live[0], true, nil
	}
	var names []string
	for _, s := range live {
		names = append(names, fmt.Sprintf("%s (--listen %s)", s.Project, s.Listen))
	}
	return composeServing{}, false, errors.New("several sw compose serve are running; pick one with --listen: " + strings.Join(names, ", "))
}

// The operator's last created task, so that review, approve and evidence
// can leave out --id right after sw task create.
type lastTask struct {
	Config    string `json:"configDir"`
	Listen    string `json:"listen"`
	Operation string `json:"operation"`
}

func lastTaskFile() (string, error) {
	dir, err := servingDir()
	return filepath.Join(filepath.Dir(dir), "last-task.json"), err
}

func rememberTask(config, listen, id string) {
	file, err := lastTaskFile()
	if err != nil || os.MkdirAll(filepath.Dir(filepath.Dir(file)), 0o700) != nil || privateDir(filepath.Dir(file), true) != nil {
		return // a convenience only: --id still works
	}
	atomicJSON(file, lastTask{Config: config, Listen: listen, Operation: id})
}

func rememberedTask(config, listen string) string {
	file, err := lastTaskFile()
	var t lastTask
	if err != nil || readPrivateJSON(file, &t) != nil || t.Config != config || t.Listen != listen {
		return ""
	}
	return t.Operation
}
