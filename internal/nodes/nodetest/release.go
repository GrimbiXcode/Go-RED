package nodetest

import (
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
)

// Release puts what the server releases to flows in force until the test
// ends. Without it tests reach every file and variable, but no command.
func Release(t testing.TB, p hostguard.Policy) {
	t.Helper()
	before, err := hostguard.SetPolicy(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = hostguard.SetPolicy(before) })
}
