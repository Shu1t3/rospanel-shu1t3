package core

import (
	"testing"
	"time"
)

func TestTorCommandScopeAndExpiry(t *testing.T) {
	var f torFleet
	for _, state := range []string{"external", "unsupported", "installing", "bogus", ""} {
		f.report(7, state, "")
		if _, wake := f.status(7, true); wake || f.command(7, true) != "" {
			t.Fatalf("accepted command for %q", state)
		}
	}
	f.report(7, "absent", "")
	if _, wake := f.status(7, true); !wake || f.command(8, true) != "" {
		t.Fatal("incorrect target")
	}
	n := f.nodes[7]
	n.deadline = time.Now().Add(-time.Second)
	f.nodes[7] = n
	if got, _ := f.status(7, false); got != "failed" || f.command(7, true) != "" {
		t.Fatal("expired command delivered")
	}
	n.seen = time.Now().Add(-time.Hour)
	f.nodes[7] = n
	if got, wake := f.status(7, true); got != "offline" || wake {
		t.Fatal("scheduled on offline node")
	}
}
