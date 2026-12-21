package logwriter

import (
	"bytes"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type gatedSink struct {
	entered chan struct{}
	release chan struct{}
	wrote   chan int
	once    sync.Once
	mu      sync.Mutex
	writes  [][]byte
}

func newGatedSink() *gatedSink {
	return &gatedSink{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		wrote:   make(chan int, 1<<12),
	}
}

func (g *gatedSink) Write(p []byte) (int, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	g.mu.Lock()
	g.writes = append(g.writes, bytes.Clone(p))
	g.mu.Unlock()
	g.wrote <- len(p)
	return len(p), nil
}

func (g *gatedSink) waitFor(t *testing.T, total int) {
	t.Helper()
	for got := 0; got < total; {
		select {
		case n := <-g.wrote:
			got += n
		case <-time.After(5 * time.Second):
			t.Fatalf("sink got %d of %d bytes", got, total)
		}
	}
}

func (g *gatedSink) sizes() []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]int, len(g.writes))
	for i, w := range g.writes {
		out[i] = len(w)
	}
	return out
}

var kib = append(bytes.Repeat([]byte("k"), 1023), '\n')

func stalledAfterOne(queue, more int) (*Writer, *gatedSink) {
	sink := newGatedSink()
	lw := New(sink, queue)
	_, _ = lw.Write(kib)
	<-sink.entered
	for i := 0; i < more; i++ {
		_, _ = lw.Write(kib)
	}
	return lw, sink
}

func TestBatchCappedAtBatchBytes(t *testing.T) {
	lw, sink := stalledAfterOne(200, 199)
	close(sink.release)
	sink.waitFor(t, 200<<10)
	_ = lw.Close()
	want := []int{1 << 10, batchBytes, batchBytes, batchBytes,
		7 << 10}
	if got := sink.sizes(); !reflect.DeepEqual(got, want) {
		t.Errorf("write sizes %v, want %v", got, want)
	}
	if lw.Dropped() != 0 {
		t.Errorf("dropped %d records", lw.Dropped())
	}
}

func TestDropNoticeRidesFullBatch(t *testing.T) {
	lw, sink := stalledAfterOne(100, 130)
	if lw.Dropped() != 30 {
		t.Fatalf("dropped %d, want 30", lw.Dropped())
	}
	notice := []byte("log writer dropped 30 records while stalled\n")
	close(sink.release)
	sink.waitFor(t, 101<<10+len(notice))
	_ = lw.Close()
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.writes) != 3 {
		t.Fatalf("%d writes, want 3", len(sink.writes))
	}
	full := sink.writes[1]
	if len(full) != batchBytes+len(notice) ||
		!bytes.HasSuffix(full, notice) {
		t.Errorf("full batch of %d bytes ends %q", len(full),
			full[max(0, len(full)-60):])
	}
	for _, i := range []int{0, 2} {
		if bytes.Contains(sink.writes[i], []byte("dropped")) {
			t.Errorf("write %d repeats the notice", i)
		}
	}
}

func TestCloseFlushesMoreThanOneBatch(t *testing.T) {
	const records = 2048
	lw, sink := stalledAfterOne(records, records-1)
	lw.mu.Lock()
	lw.closed = true
	close(lw.stop)
	lw.mu.Unlock()
	close(sink.release)
	_ = lw.Close()
	total := 0
	for _, n := range sink.sizes() {
		total += n
	}
	if total != records<<10 {
		t.Errorf("Close flushed %d of %d bytes", total,
			records<<10)
	}
}

func shortCloseWait(t *testing.T) {
	t.Helper()
	old := closeWait
	closeWait = 50 * time.Millisecond
	t.Cleanup(func() { closeWait = old })
}

func TestCloseWaitIsFiveSeconds(t *testing.T) {
	if closeWait != 5*time.Second {
		t.Errorf("closeWait %v, want 5s", closeWait)
	}
}

func TestCloseGivesUpOnStalledSink(t *testing.T) {
	shortCloseWait(t)
	lw, sink := stalledAfterOne(100, 9)
	closed := make(chan struct{})
	go func() {
		_ = lw.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while the sink was stalled")
	}
	if lw.Dropped() != 10 {
		t.Errorf("dropped %d, want the 10 unwritten records",
			lw.Dropped())
	}
	_, _ = lw.Write(kib)
	if lw.Dropped() != 11 {
		t.Errorf("dropped %d after a late write, want 11", lw.Dropped())
	}
	close(sink.release)
	select {
	case <-lw.done:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not stop after the sink recovered")
	}
	_ = lw.Close()
	if lw.Dropped() != 11 {
		t.Errorf("second Close changed dropped to %d", lw.Dropped())
	}
}

func TestWritesRacingCloseAreWrittenOrCounted(t *testing.T) {
	const writers, each = 8, 2000
	var out syncBuf
	lw := New(&out, 1<<16)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < each; j++ {
				_, _ = lw.Write([]byte("x\n"))
			}
		}()
	}
	close(start)
	_ = lw.Close()
	wg.Wait()
	written := uint64(strings.Count(out.String(), "x\n"))
	if written+lw.Dropped() != writers*each {
		t.Errorf("written %d + dropped %d != %d", written,
			lw.Dropped(), writers*each)
	}
}

type permitSink struct {
	entered chan struct{}
	permit  chan struct{}
}

func (p *permitSink) Write(b []byte) (int, error) {
	p.entered <- struct{}{}
	<-p.permit
	return len(b), nil
}

func TestCloseCountsOnlyUnwrittenRecords(t *testing.T) {
	shortCloseWait(t)
	sink := &permitSink{entered: make(chan struct{}, 8),
		permit: make(chan struct{}, 8)}
	lw := New(sink, 4)
	_, _ = lw.Write(kib)
	<-sink.entered
	for i := 0; i < 5; i++ {
		_, _ = lw.Write(kib)
	}
	if lw.Dropped() != 1 {
		t.Fatalf("dropped %d with a full queue, want 1", lw.Dropped())
	}
	sink.permit <- struct{}{}
	<-sink.entered
	sink.permit <- struct{}{}
	_, _ = lw.Write(kib)
	<-sink.entered
	closed := make(chan struct{})
	go func() {
		_ = lw.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while the sink was stalled")
	}
	if lw.Dropped() != 2 {
		t.Errorf("dropped %d, want the full-queue record and the "+
			"one stuck in the sink", lw.Dropped())
	}
	close(sink.permit)
	select {
	case <-lw.done:
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not stop after the sink recovered")
	}
}
