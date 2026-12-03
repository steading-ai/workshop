// Command gk is Steading's groundskeeper: gk init, plan, apply, check and
// version over the steading foundation (docs/foundation.md).
package main

import (
	"github.com/steading-ai/workshop/foundation"
	"github.com/steading-ai/workshop/groundskeeper/gk"
)

func main() { gk.Main(foundation.Steading()) }
