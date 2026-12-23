// Command lipot-load 는 lipot 서버에 부하를 주고 지연과 처리량을 잰다.
//
//	LIPOT_LOAD_API_KEY=... lipot-load --url http://127.0.0.1:8080 --service svc --conns 100 --rate 500
package main

import (
	"fmt"
	"os"

	"github.com/rcnd-labs/rcnd-go/apps"

	"github.com/rcnd-labs/lipot/internal/runner/load"
)

func main() {
	exitCode, err := apps.CreateAndRun("lipot-load", load.Command, load.Options()...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lipot-load: %v\n", err)
	}
	os.Exit(exitCode)
}
