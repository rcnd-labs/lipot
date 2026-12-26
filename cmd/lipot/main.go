// Command lipot 은 lipot 서버를 실행한다.
package main

import (
	"fmt"
	"os"

	"github.com/rcnd-labs/rcnd-go/apps"

	"github.com/rcnd-labs/lipot/internal/runner"
)

// version, build 는 빌드할 때 -ldflags 로 바꾼다.
var (
	version = "0.6.0-dev"
	build   = "local"
)

func main() {
	r := runner.New()
	r.Version = version
	opts := append(runner.Options(),
		apps.WithVersion(version, build),
		apps.WithPreparer(r.Prepare),
		apps.WithFinalizer(r.Finalize),
	)
	exitCode, err := apps.CreateAndRun("lipot", r.Run, opts...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lipot: %v\n", err)
	}
	os.Exit(exitCode)
}
