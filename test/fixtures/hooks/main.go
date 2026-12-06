// Command hooks is the test image's fixture hook program.
package main

import (
	"github.com/chalkos-dev/chalkos/pkg/hook"
	"github.com/chalkos-dev/chalkos/test/fixtures/hooks/fixture"
)

func main() { hook.Serve(fixture.Handlers()...) }
