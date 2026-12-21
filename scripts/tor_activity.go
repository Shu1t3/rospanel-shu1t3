package torinstaller

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BridgeActivity tracks open streams, the last successful first hop and failures.
// Several circuits may be built at once, including idle standby circuits.
type BridgeActivity struct {
	Available  bool            `json:"available"`
	InUse      []int           `json:"in_use,omitempty"`
	Active     int             `json:"active,omitempty"`
	LastUsedAt int64           `json:"last_used_at,omitempty"`
	SwitchedAt int64           `json:"switched_at,omitempty"`
	Failures   []BridgeFailure `json:"failures,omitempty"`
}

type BridgeFailure struct {
	Bridge int    `json:"bridge"`
	At     int64  `json:"at"`
	Reason string `json:"reason"`
}

const MaxBridgeFailures = 20

type bridgeMonitor struct {
	mu       sync.Mutex
	config   [32]byte
	activity BridgeActivity
}

func (m *bridgeMonitor) snapshot(cfg []byte) *BridgeActivity {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sha256.Sum256(cfg) != m.config || !m.activity.Available {
		return &BridgeActivity{}
	}
	a := m.activity
	a.InUse = slices.Clone(a.InUse)
	a.Failures = slices.Clone(a.Failures)
	return &a
}

// Only ordinal numbers and fixed event types cross the service boundary.
type bridgeEvent struct {
	Number int
	Kind   string
}

func (m *bridgeMonitor) record(e bridgeEvent, now int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := &m.activity
	if e.Kind == "connected" {
		a.Available = true
		return
	}
	if !a.Available || e.Number < 1 || e.Number > 16 {
		return
	}
	switch e.Kind {
	case "idle":
		if pos, ok := slices.BinarySearch(a.InUse, e.Number); ok {
			a.InUse = slices.Delete(a.InUse, pos, pos+1)
		}
	case "used", "open":
		if pos, ok := slices.BinarySearch(a.InUse, e.Number); !ok {
			a.InUse = slices.Insert(a.InUse, pos, e.Number)
		}
		if e.Kind == "open" {
			return
		}
		if a.Active != 0 && a.Active != e.Number {
			a.SwitchedAt = now
		}
		a.Active, a.LastUsedAt = e.Number, now
	case "failed", "disconnected":
		f := BridgeFailure{e.Number, now, e.Kind}
		if len(a.Failures) > 0 && a.Failures[0] == f {
			return
		}
		a.Failures = append([]BridgeFailure{f}, a.Failures[:min(len(a.Failures), MaxBridgeFailures-1)]...)
	}
}

type bridgeIndex struct {
	streams  map[uint64]int
	counts   [17]int
	hops     map[string]int
	circuits map[uint64]int
}

func indexBridges(cfg string) *bridgeIndex {
	idx := &bridgeIndex{hops: map[string]int{}, circuits: map[uint64]int{}, streams: map[uint64]int{}}
	for n, line := range strings.Split(cfg, "\nBridge ")[1:] {
		fields := strings.Fields(line)
		if len(fields) < 3 || n >= 16 {
			continue
		}
		for _, key := range []string{fields[1], "$" + strings.ToUpper(fields[2])} {
			if _, exists := idx.hops[key]; exists {
				idx.hops[key] = 0
			} else {
				idx.hops[key] = n + 1
			}
		}
	}
	return idx
}

func (i *bridgeIndex) hop(name string) int {
	if strings.HasPrefix(name, "$") {
		if end := strings.IndexAny(name, "~,="); end >= 0 {
			name = name[:end]
		}
		name = strings.ToUpper(name)
	}
	return i.hops[name]
}

func (i *bridgeIndex) circuit(fields []string) {
	if len(fields) < 2 {
		return
	}
	id, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || id == 0 {
		return
	}
	switch fields[1] {
	case "BUILT":
		delete(i.circuits, id)
		if len(fields) > 2 && len(i.circuits) < 4096 {
			if n := i.hop(fields[2]); n != 0 {
				i.circuits[id] = n
			}
		}
	case "LAUNCHED", "FAILED", "CLOSED":
		delete(i.circuits, id)
	}
}

func (i *bridgeIndex) stream(fields []string) bridgeEvent {
	if len(fields) < 4 {
		return bridgeEvent{}
	}
	id, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || id == 0 {
		return bridgeEvent{}
	}
	switch fields[1] {
	case "SUCCEEDED":
		cid, err := strconv.ParseUint(fields[2], 10, 64)
		if n := i.circuits[cid]; err == nil && n != 0 && i.streams[id] == 0 && len(i.streams) < 16384 {
			i.streams[id] = n
			i.counts[n]++
			return bridgeEvent{n, "used"}
		}
	case "CLOSED", "FAILED", "DETACHED":
		if n := i.streams[id]; n != 0 {
			delete(i.streams, id)
			i.counts[n]--
			if i.counts[n] == 0 {
				return bridgeEvent{n, "idle"}
			}
		}
	}
	return bridgeEvent{}
}

// Ignore the destination and stream metadata. A failed stream alone says
// nothing about the health of its first hop.
func (i *bridgeIndex) parse(line string) bridgeEvent {
	fields := strings.Fields(line)
	if len(fields) < 4 || fields[0] != "650" {
		return bridgeEvent{}
	}
	switch fields[1] {
	case "CIRC":
		i.circuit(fields[2:])
	case "STREAM":
		return i.stream(fields[2:])
	case "ORCONN":
		n := i.hop(fields[2])
		if n == 0 {
			return bridgeEvent{}
		}
		switch fields[3] {
		case "FAILED":
			return bridgeEvent{n, "failed"}
		case "CLOSED":
			// Routine retirement of an idle connection is not a failure.
			for _, f := range fields[4:] {
				if v, ok := strings.CutPrefix(f, "NCIRCS="); ok {
					if count, err := strconv.Atoi(v); err == nil && count > 0 {
						return bridgeEvent{n, "disconnected"}
					}
				}
				switch f {
				case "REASON=IO_ERROR", "REASON=TIMEOUT", "REASON=CONNECTRESET", "REASON=CONNECTREFUSED", "REASON=TLS_ERROR":
					return bridgeEvent{n, "disconnected"}
				}
			}
		}
	}
	return bridgeEvent{}
}

// Subscribe before taking the initial snapshot so circuits built during
// startup are covered. Tor serializes each multiline control reply.
func readEvents(ctx context.Context, c net.Conn, cookie []byte, idx *bridgeIndex, emit func(bridgeEvent)) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if len(cookie) != 32 {
		return
	}
	if _, err := fmt.Fprintf(c, "AUTHENTICATE %x\r\n", cookie); err != nil {
		return
	}
	scan := bufio.NewScanner(c)
	if !scan.Scan() || scan.Text() != "250 OK" {
		return
	}
	if _, err := fmt.Fprint(c, "SETEVENTS CIRC STREAM ORCONN\r\nGETINFO circuit-status stream-status\r\n"); err != nil {
		return
	}
	if !scan.Scan() || scan.Text() != "250 OK" {
		return
	}
	initial := ""
	for scan.Scan() {
		line := scan.Text()
		switch {
		case line == "250-circuit-status=", line == "250-stream-status=":
			// Empty lists use a single-line reply.
			continue
		case line == "250+circuit-status=":
			initial = "circuits"
		case line == "250+stream-status=":
			initial = "streams"
		case line == ".":
			initial = ""
		case line == "250 OK":
			_ = c.SetDeadline(time.Time{})
			emit(bridgeEvent{Kind: "connected"})
			for n, count := range idx.counts {
				if count > 0 {
					emit(bridgeEvent{n, "open"})
				}
			}
		case initial == "circuits":
			idx.circuit(strings.Fields(line))
		case initial == "streams":
			idx.stream(strings.Fields(line))
		case strings.HasPrefix(line, "650 "):
			if e := idx.parse(line); e.Number != 0 {
				emit(e)
			}
		default:
			return
		}
	}
}

func watchControl(ctx context.Context, cfg []byte, emit func(bridgeEvent)) error {
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", "/run/tor/control")
	if err != nil {
		return err
	}
	cookie, err := os.ReadFile("/run/tor/control.authcookie")
	if err != nil {
		c.Close()
		return err
	}
	readEvents(ctx, c, cookie, indexBridges(string(cfg)), emit)
	return nil
}

// Debian's control cookie is normally readable only by debian-tor.
// The panel's restricted root service does not have CAP_DAC_OVERRIDE.
// Run only the event reader as the Tor user, without changing file modes.
func bridgeHelper() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The parent holds stdin open for the lifetime of the monitor.
	go func() {
		var b [1]byte
		_, _ = os.Stdin.Read(b[:]) // Data, EOF and errors all end the session.
		cancel()
	}()
	_, _, cfg := readConfig("/etc/tor/torrc")
	if cfg == nil {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	_ = watchControl(ctx, cfg, func(e bridgeEvent) {
		if enc.Encode(e) != nil {
			cancel()
		}
	})
}

func monitorSession(ctx context.Context, cfg []byte, emit func(bridgeEvent)) {
	err := watchControl(ctx, cfg, emit)
	if !errors.Is(err, os.ErrPermission) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/systemd-run", "--quiet", "--pipe", "--wait", "--collect", "--uid=debian-tor", exe, "tor", "watch-bridges")
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	defer out.Close()
	if cmd.Start() != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { in.Close(); out.Close() })
	defer stop()
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		var e bridgeEvent
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			break
		}
		emit(e)
	}
	in.Close()
	_ = cmd.Wait() // The monitor reconnects on every helper exit.
}

// Forget the old ordinals as soon as a change is observed, even if the
// previous file is restored before the next connection attempt.
func (m *bridgeMonitor) disconnected(changed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if changed {
		m.activity = BridgeActivity{}
		return
	}
	m.activity.Available = false
	m.activity.InUse = nil
}

// RunBridgeMonitor is owned by the service context. Never open a control
// connection for a direct, external or unsupported installation.
func (i *Installer) RunBridgeMonitor(ctx context.Context) {
	m := &i.bridges
	for ctx.Err() == nil {
		_, _, cfg := hostConfig()
		key := sha256.Sum256(cfg)
		m.mu.Lock()
		if key != m.config {
			m.activity = BridgeActivity{}
			m.config = key
		}
		m.mu.Unlock()
		delay := 15 * time.Second
		if cfg != nil {
			child, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				defer close(done)
				monitorSession(child, cfg, func(e bridgeEvent) { m.record(e, time.Now().Unix()) })
			}()
			changed := false
			for child.Err() == nil {
				select {
				case <-done:
					cancel()
				case <-child.Done():
				case <-time.After(10 * time.Second):
					if _, _, current := hostConfig(); sha256.Sum256(current) != key {
						changed = true
						cancel()
					}
				}
			}
			cancel()
			<-done
			m.disconnected(changed)
			if changed {
				continue
			}
			delay = 10 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
