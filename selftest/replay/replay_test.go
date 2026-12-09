package replay

import (
	"os"
	"testing"
	"time"
)

func TestSelection(t *testing.T) {
	fail := os.Getenv("PEIRA_SELFTEST_REPLAY") == "1"
	if fail {
		t.Cleanup(func() { time.Sleep(5 * time.Second) })
	}
	t.Run("footprint", func(t *testing.T) {
		if fail {
			t.Fatal("footprint: expected 128 bytes, measured 256")
		}
	})
}

func TestSelectionSibling(t *testing.T) {}
