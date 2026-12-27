package filetransfer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/GrimbiXcode/Go-RED/internal/filestore/storetest"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// A file under way when the flow stops is put away if the flow gets through
// with it at once, and comes again if not.
func TestIncoming_Stop(t *testing.T) {
	for name, takes := range map[string]time.Duration{"soon": 200 * time.Millisecond, "long": 4 * time.Second} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := storetest.NewS3(t, "plant")
			server.Put("x/a", "a")
			busy := make(chan struct{})
			f := &flow{kind: kindS3, place: s3Bucket(t, server)}
			f.handle = func(registry.Msg) error { close(busy); time.Sleep(takes); return nil }
			cancel, ended := f.run(t, map[string]any{"then": thenRemove})
			<-busy
			begin := time.Now()
			cancel()
			<-ended
			assert.Less(t, time.Since(begin), stopWait+time.Second)
			if name == "soon" {
				assert.Empty(t, server.Keys())
			} else {
				assert.Equal(t, []string{"x/a"}, server.Keys())
			}
		})
	}
}

// A server that does not answer does not hold up the stop.
func TestIncoming_StopWithoutAnswer(t *testing.T) {
	server := storetest.NewSFTP(t)
	f := &flow{kind: kindSFTP, place: sftpServer(t, server, nil)}
	cancel, ended := f.run(t, map[string]any{"then": thenRemove})
	soon(t, func() bool { return server.Logins.Load() == 1 }, "connected")
	server.Freeze(true)
	time.Sleep(50 * time.Millisecond)
	begin := time.Now()
	cancel()
	<-ended
	assert.Less(t, time.Since(begin), 3*time.Second)
}
