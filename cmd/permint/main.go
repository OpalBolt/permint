// Command permint mints one short-lived, scoped GitHub session token
// per agent launch, keeps it fresh through a detached Refresher, and
// revokes it when the Session ends. The build map lives in
// .scratch/permint-go/map.md; the reference shell it ports stays
// untracked at the repo root until close-out.
package main

import (
	"os"

	"github.com/OpalBolt/permint/internal/permint"
)

func main() { os.Exit(permint.Main()) }
