package ship

import (
	"io"
	"testing"
)

// Both of a command's outputs are copied into it at once, and io.Copy writes with ReadFrom when there is one: one lent by
// the buffer inside would go around the lock (MIM-246: a switch commits the stopped agent's work this way).
func TestSharedIsOnlyWrittenUnderItsLock(t *testing.T) {
	var all shared
	if _, ok := any(&all).(io.ReaderFrom); ok {
		t.Error("io.Copy goes around the lock")
	}
	if _, err := all.Write([]byte("said")); err != nil || all.String() != "said" {
		t.Errorf("%q, %v", all.String(), err)
	}
}
