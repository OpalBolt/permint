// Command scm-token mints one short-lived, scoped GitHub session token
// per agent launch, keeps it fresh through a detached Refresher, and
// revokes it when the Session ends. The build map lives in
// .scratch/scm-token-go/map.md; the reference shell it ports stays
// untracked at the repo root until close-out.
package main

import (
	"os"

	"github.com/OpalBolt/scm-token/internal/scmtoken"
)

func main() { os.Exit(scmtoken.Main()) }
