// Command seriesprune finds metrics and labels that nobody uses in Grafana
// Mimir, Prometheus or Thanos, and generates config that removes them.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
)

// Set at build time by the release build, with
// -ldflags "-X main.version=... -X main.commit=... -X main.date=...".
// They must stay variables: the linker cannot replace constants.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// info describes the build that is running.
type info struct {
	version string
	commit  string
	date    string
}

func (i info) String() string {
	if i.commit == "none" {
		return i.version // "go install" knows only the version
	}
	return fmt.Sprintf("%s (commit %s, built %s)", i.version, i.commit, i.date)
}

// withRecorded fills in the version for a program that was not made by the
// release build. Go records it in every program: the version that was given to
// "go install ...@v0.1.0", or one made from the last commit.
func (i info) withRecorded(build *debug.BuildInfo) info {
	if i.version != "dev" || build == nil {
		return i
	}
	if v := build.Main.Version; v != "" && v != "(devel)" {
		i.version = strings.TrimPrefix(v, "v") // as in a release
	}
	return i
}

func main() {
	os.Exit(run())
}

// run returns the exit code. It is separate from main because os.Exit would
// skip the deferred call.
func run() int {
	// Ctrl+C cancels ctx, which stops running requests.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	recorded, _ := debug.ReadBuildInfo() // nil if there is none
	cmd := rootCommand(info{version: version, commit: commit, date: date}.withRecorded(recorded))
	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	return 0
}
