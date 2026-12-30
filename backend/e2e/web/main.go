// Command web is the TowerCrane that the browser tests use (backend/e2e/run.sh
// web): two projects, one of them waiting for a "yes".
//
//	web <folder for its files> <built frontend>
//
// It prints its address once it is ready, and runs until it is killed.
package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/e2e"
	"github.com/JESUSLUG/TowerCrane/backend/e2e/harness"
)

type fatal struct{}

func (fatal) Helper()                           {}
func (fatal) Logf(format string, args ...any)   { log.Printf(format, args...) }
func (fatal) Fatalf(format string, args ...any) { log.Fatalf(format, args...) }

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: web <folder for its files> <built frontend>")
	}
	env, err := harness.Start("127.0.0.1:0", os.Args[1], os.Args[2], e2e.Scenarios)
	if err != nil {
		log.Fatal(err)
	}
	if err := env.AddCloudAccount("floci-backup"); err != nil { // to switch a group to it
		log.Fatal(err)
	}
	env.NewProject(fatal{}, "job").Refresh()
	groups := env.NewProject(fatal{}, "groups")
	groups.Refresh()
	groups.Wait("lambda@sandbox", "awaiting_yes")

	fmt.Println(strings.TrimSuffix(env.URL, "/api/v1"))
	select {}
}
