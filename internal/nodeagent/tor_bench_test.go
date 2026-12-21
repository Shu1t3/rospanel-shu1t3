package nodeagent

import (
	"path/filepath"
	"testing"

	"github.com/Shu1t3/rospanel-shu1t3/internal/xray"
)

func BenchmarkBuildSyncRequest(b *testing.B) {
	dir := b.TempDir()
	a := &Agent{dataDir: dir, sup: xray.NewSupervisor("", filepath.Join(dir, "config.json"), dir), certPath: filepath.Join(dir, "cert.pem"), state: &persistState{}}
	a.startTorMonitor(b.Context())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = a.buildSyncRequest()
	}
}
