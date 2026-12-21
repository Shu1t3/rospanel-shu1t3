package torinstaller

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

const sampleBridges = "\nBridge webtunnel a:1 ABC url=https://example.org/private\nBridge webtunnel b:2 DEF url=https://example.org/private\n"

func TestBridgeStreams(t *testing.T) {
	i := indexBridges(sampleBridges)
	m := bridgeMonitor{config: sha256.Sum256([]byte(sampleBridges))}
	m.record(bridgeEvent{Kind: "connected"}, 1)
	send := func(line string) { m.record(i.parse("650 "+line), 2) }
	send("CIRC 1 BUILT $abc~x,$DEF")
	send("CIRC 2 BUILT $DEF=y,$ABC")
	send("STREAM 4 FAILED 1 private:443")
	if m.activity.Active != 0 || len(m.activity.Failures) > 0 {
		t.Fatal("idle circuit or destination failure counted")
	}
	send("STREAM 5 SUCCEEDED 2 private:443")
	send("STREAM 6 SUCCEEDED 1 private:443")
	send("STREAM 7 SUCCEEDED 1 private:443")
	send("STREAM 7 CLOSED 0 private:443")
	snap := m.snapshot([]byte(sampleBridges))
	if !slices.Equal(snap.InUse, []int{1, 2}) || snap.Active != 1 || snap.SwitchedAt != 2 {
		t.Fatal(snap)
	}
	send("CIRC 1 CLOSED")
	send("STREAM 6 CLOSED 0 private:443")
	send("STREAM 8 SUCCEEDED 1 private:443")
	send("STREAM 5 DETACHED 0 private:443")
	send("ORCONN $ABC CLOSED REASON=DONE")
	send("ORCONN $AAA FAILED")
	send("ORCONN $DEF~y CLOSED NCIRCS=2")
	send("ORCONN a:1 FAILED")
	send("ORCONN a:1 FAILED")
	if len(m.activity.InUse) != 0 || len(snap.InUse) != 2 || len(m.activity.Failures) != 2 || m.activity.Failures[1].Bridge != 2 {
		t.Fatal(m.activity)
	}
	for at := int64(3); at <= 30; at++ {
		m.record(bridgeEvent{1, "failed"}, at)
	}
	if f := m.activity.Failures; len(f) != 20 || f[0].At != 30 || f[19].At != 11 {
		t.Fatal(f)
	}
	if m.snapshot([]byte("changed")).Available {
		t.Fatal("stale config")
	}
	b, _ := json.Marshal(m.activity)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "ABC") {
		t.Fatal("metadata exposed")
	}
	if indexBridges(sampleBridges+sampleBridges).hop("$ABC") != 0 {
		t.Fatal("ambiguous ordinal")
	}
}

// Exhaust all 5^6 short traces. Only a different successful first hop
// changes the switch time, even across intervening failures and closures.
func TestBridgeSwitchTraces(t *testing.T) {
	events := []bridgeEvent{{1, "used"}, {2, "used"}, {1, "failed"}, {2, "disconnected"}, {1, "idle"}}
	for trace := 0; trace < 15625; trace++ {
		var m bridgeMonitor
		m.activity.Available = true
		last, switched, used := 0, int64(0), int64(0)
		code := trace
		for at := int64(1); at <= 6; at++ {
			digit := code % 5
			code /= 5
			m.record(events[digit], at)
			if digit < 2 {
				if last != 0 && last != digit+1 {
					switched = at
				}
				last, used = digit+1, at
			}
			if m.activity.Active != last || m.activity.LastUsedAt != used || m.activity.SwitchedAt != switched {
				t.Fatalf("trace %d step %d", trace, at)
			}
		}
	}
}

func TestBridgeControl(t *testing.T) {
	for _, streams := range []string{"250-stream-status=\r\n", "250+stream-status=\r\n2 SUCCEEDED 8 private:443\r\n.\r\n"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		client, server := net.Pipe()
		if err := server.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		var m bridgeMonitor
		go func() {
			defer close(done)
			readEvents(ctx, client, make([]byte, 32), indexBridges(sampleBridges), func(e bridgeEvent) {
				m.record(e, 100)
				if e.Kind == "used" {
					cancel()
				}
			})
		}()
		sc := bufio.NewScanner(server)
		if !sc.Scan() || sc.Text() != "AUTHENTICATE "+strings.Repeat("0", 64) {
			t.Fatal("auth")
		}
		fmt.Fprint(server, "250 OK\r\n")
		if !sc.Scan() || sc.Text() != "SETEVENTS CIRC STREAM ORCONN" || !sc.Scan() || sc.Text() != "GETINFO circuit-status stream-status" {
			t.Fatal("subscription")
		}
		fmt.Fprint(server, "250 OK\r\n250+circuit-status=\r\n8 BUILT $ABC~x\r\n9 BUILT $DEF~y\r\n.\r\n"+streams+"250 OK\r\n650 STREAM 3 SUCCEEDED 9 private:80\r\n")
		<-done
		cancel()
		server.Close()
		if !m.activity.Available || m.activity.Active != 2 || m.activity.SwitchedAt != 0 || len(m.activity.InUse) != 1+strings.Count(streams, "SUCCEEDED") {
			t.Fatal(m.activity)
		}
	}
}

func TestBridgeReconnect(t *testing.T) {
	var m bridgeMonitor
	m.record(bridgeEvent{Kind: "connected"}, 1)
	m.record(bridgeEvent{2, "used"}, 2)
	m.record(bridgeEvent{1, "failed"}, 3)
	m.disconnected(false)
	m.record(bridgeEvent{Kind: "connected"}, 4)
	if len(m.activity.InUse) != 0 || m.activity.Active != 2 || len(m.activity.Failures) != 1 {
		t.Fatal("lost history or kept stale streams")
	}
	m.disconnected(true)
	m.record(bridgeEvent{Kind: "connected"}, 5)
	if m.activity.Active != 0 || len(m.activity.Failures) != 0 {
		t.Fatal("old ordinals survived a config change")
	}
}
