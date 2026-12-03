// Command hooks is the test image's fixture hook program.
package main

import (
	"github.com/trevex/chalkos/pkg/hook"
	"github.com/trevex/chalkos/test/fixtures/hooks/fixture"
)

func main() { hook.Serve(fixture.Handlers()...) }
