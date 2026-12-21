package config

import (
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patrickdk77/aws-s3-proxy/internal/logwriter"
	"github.com/stretchr/testify/assert"
)

func keepAccessLog(t *testing.T) {
	t.Helper()
	oldLog, oldWriter := AccessLog, AccessLogWriter
	t.Cleanup(func() {
		if AccessLogWriter != oldWriter {
			FlushAccessLog()
		}
		AccessLog, AccessLogWriter = oldLog, oldWriter
	})
}

type gate struct {
	release chan struct{}
	mu      sync.Mutex
	out     strings.Builder
}

func (g *gate) Write(p []byte) (int, error) {
	<-g.release
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.out.Write(p)
}

func (g *gate) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.out.String()
}

func TestFlushAccessLogWaitsForQueuedLines(t *testing.T) {
	keepAccessLog(t)
	sink := &gate{release: make(chan struct{})}
	AccessLogWriter = logwriter.New(sink, 0)
	AccessLog = log.New(AccessLogWriter, "", 0)
	for _, l := range []string{"one", "two", "three"} {
		AccessLog.Print(l)
	}
	done := make(chan struct{})
	go func() {
		FlushAccessLog()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("FlushAccessLog returned before the lines " +
			"were written")
	case <-time.After(100 * time.Millisecond):
	}
	close(sink.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("FlushAccessLog did not return")
	}
	assert.Equal(t, "one\ntwo\nthree\n", sink.String())
	AccessLog.Print("late")
	assert.Equal(t, "one\ntwo\nthree\n", sink.String())
}

func TestFlushAccessLogReportsDrops(t *testing.T) {
	keepAccessLog(t)
	var logs strings.Builder
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	sink := &gate{release: make(chan struct{})}
	AccessLogWriter = logwriter.New(sink, 1)
	for i := 0; i < 10; i++ {
		_, _ = AccessLogWriter.Write([]byte("line\n"))
	}
	close(sink.release)
	FlushAccessLog()
	assert.Contains(t, logs.String(), "[config] access log dropped ")
	assert.Contains(t, logs.String(), " records in total")
}

func TestFlushAccessLogWithoutWriter(t *testing.T) {
	keepAccessLog(t)
	AccessLogWriter = nil
	assert.NotPanics(t, FlushAccessLog)
}

func TestAccessLogGoesToStdout(t *testing.T) {
	keepAccessLog(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	stdout := os.Stdout
	os.Stdout = w
	setupWith(t, map[string]string{"ACCESS_LOG": "true"})
	os.Stdout = stdout
	assert.True(t, Config.AccessLog)
	AccessLog.Print("GET /x 200")
	FlushAccessLog()
	_ = w.Close()
	out, err := io.ReadAll(r)
	assert.NoError(t, err)
	assert.Equal(t, "GET /x 200\n", string(out))
}

func TestAccessLogOffByDefault(t *testing.T) {
	keepAccessLog(t)
	AccessLog, AccessLogWriter = nil, nil
	setupWith(t, map[string]string{"ACCESS_LOG": "false"})
	assert.False(t, Config.AccessLog)
	assert.Nil(t, AccessLogWriter)
	assert.Nil(t, AccessLog)
}
