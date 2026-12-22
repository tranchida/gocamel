package file

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gocamel "github.com/tranchida/gocamel"
)

func TestCreateEndpoint_RejectsTraversal(t *testing.T) {
	c := NewFileComponent()
	for _, uri := range []string{
		"file://../../etc/passwd",
		"file://data/../../etc/passwd",
	} {
		if _, err := c.CreateEndpoint(uri); err == nil {
			t.Errorf("expected %q to be rejected as traversal", uri)
		}
	}
}

// A filename may legitimately contain two adjacent dots. The previous
// strings.Contains(path, "..") check rejected these.
func TestCreateEndpoint_AllowsDoubleDotInFilename(t *testing.T) {
	c := NewFileComponent()
	dir := t.TempDir()
	uri := "file://" + filepath.Join(dir, "report..v2.txt")
	if _, err := c.CreateEndpoint(uri); err != nil {
		t.Fatalf("expected filename with '..' to be accepted, got %v", err)
	}
}

func TestCreateEndpoint_RejectsNullByte(t *testing.T) {
	c := NewFileComponent()
	if _, err := c.CreateEndpoint("file:///tmp/evil\x00.txt"); err == nil {
		t.Error("expected null byte to be rejected")
	}
}

func TestFileProducer_WritesBody(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")

	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + target)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := ep.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}

	ex := gocamel.NewExchange(context.Background())
	ex.SetBody("hello")
	if err := prod.Send(ex); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestFileProducer_RejectsUnsupportedBody(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, _ := c.CreateEndpoint("file://" + filepath.Join(dir, "x.txt"))
	prod, _ := ep.CreateProducer()

	ex := gocamel.NewExchange(context.Background())
	for _, body := range []any{nil, map[string]any{"a": 1}} {
		ex.SetBody(body)
		if err := prod.Send(ex); err == nil {
			t.Errorf("expected an error for a %T body", body)
		}
	}
	assert.NoFileExists(t, filepath.Join(dir, "x.txt"))
}

// waitForStableFile must not report a file as ready while it is still growing.
func TestWaitForStableFile_WaitsForSlowWriter(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "slow.bin")

	f, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			f.Write([]byte("chunk-of-data"))
			f.Sync()
			time.Sleep(60 * time.Millisecond)
		}
		f.Close()
	}()

	ok := waitForStableFile(context.Background(), target, 5*time.Second, 50*time.Millisecond)
	wg.Wait()
	if !ok {
		t.Fatal("expected the file to stabilise before the timeout")
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	// All five chunks must be present: the point of the read lock is that we
	// do not observe a partially written file.
	if len(got) != len("chunk-of-data")*5 {
		t.Errorf("got %d bytes, want %d (partial read)", len(got), len("chunk-of-data")*5)
	}
}

func TestWaitForStableFile_TimesOut(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "growing.bin")
	f, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// Writer appends far more frequently than the poller samples: with a 1ms
	// write period against a 50ms poll interval, every sample is guaranteed to
	// observe a change regardless of filesystem mtime resolution. Using a
	// 10ms writer with a 50ms poll is flaky on CI runners whose overlay
	// filesystems batch or coarsen metadata updates.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				f.Write([]byte("x"))
				f.Sync()
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	ok := waitForStableFile(context.Background(), target, 300*time.Millisecond, 50*time.Millisecond)
	close(stop)
	wg.Wait()
	if ok {
		t.Error("expected a continuously growing file to time out")
	}
}

func TestWaitForStableFile_MissingFile(t *testing.T) {
	if waitForStableFile(context.Background(), filepath.Join(t.TempDir(), "nope"), time.Second, 10*time.Millisecond) {
		t.Error("expected false for a missing file")
	}
}

func TestWaitForStableFile_ContextCancelled(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitForStableFile(ctx, target, time.Second, 50*time.Millisecond) {
		t.Error("expected false when the context is already cancelled")
	}
}

// The directory consumer must deliver the complete file, not a truncated
// prefix observed at Create time.
func TestFileConsumer_DeliversCompleteFile(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir)
	if err != nil {
		t.Fatal(err)
	}

	payload := make([]byte, 0, 64*1024)
	for i := 0; i < 64*1024; i++ {
		payload = append(payload, byte('a'+i%26))
	}

	received := make(chan []byte, 1)
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		body, _ := ex.GetIn().GetBody().([]byte)
		select {
		case received <- body:
		default:
		}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer consumer.Stop()

	time.Sleep(150 * time.Millisecond)

	// Write in chunks with pauses, the pattern that produced truncated reads.
	target := filepath.Join(dir, "payload.dat")
	f, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(payload); i += 8 * 1024 {
		end := min(i+8*1024, len(payload))
		if _, err := f.Write(payload[i:end]); err != nil {
			t.Fatal(err)
		}
		f.Sync()
		time.Sleep(30 * time.Millisecond)
	}
	f.Close()

	select {
	case got := <-received:
		if len(got) != len(payload) {
			t.Errorf("received %d bytes, want %d (partial read)", len(got), len(payload))
		}
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the file exchange")
	}
}

func TestFileConsumer_SetsCamelHeaders(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "testfile.txt")
	if err := os.WriteFile(filePath, []byte("camel-test"), 0644); err != nil {
		t.Fatal(err)
	}

	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + filePath)
	if err != nil {
		t.Fatal(err)
	}

	received := make(chan *gocamel.Exchange, 1)
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		received <- ex
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer consumer.Stop()

	select {
	case ex := <-received:
		name, ok := ex.GetIn().GetHeader(gocamel.CamelFileName)
		if !ok || name != "testfile.txt" {
			t.Errorf("expected CamelFileName 'testfile.txt', got %v", name)
		}
		path, ok := ex.GetIn().GetHeader(gocamel.CamelFilePath)
		if !ok || path != filePath {
			t.Errorf("expected CamelFilePath %q, got %v", filePath, path)
		}
		length, ok := ex.GetIn().GetHeader(gocamel.CamelFileLength)
		if !ok || length != int64(len("camel-test")) {
			t.Errorf("expected CamelFileLength %d, got %v", len("camel-test"), length)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for consumer")
	}
}

func TestFileProducer_WritesWithCamelFileNameHeader(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := ep.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}

	ex := gocamel.NewExchange(context.Background())
	ex.GetIn().SetHeader(gocamel.CamelFileName, "nested.txt")
	ex.SetBody("dynamic filename content")
	if err := prod.Send(ex); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(dir, "nested.txt")
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "dynamic filename content" {
		t.Errorf("got %q, want 'dynamic filename content'", string(got))
	}
}

func TestFileProducer_RejectsTraversingCamelFileName(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := ep.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}

	names := []string{
		"../evil.txt",
		filepath.Join("..", "evil.txt"),
		filepath.Join(string(filepath.Separator), "etc", "passwd"),
	}
	for _, name := range names {
		ex := gocamel.NewExchange(context.Background())
		ex.GetIn().SetHeader(gocamel.CamelFileName, name)
		ex.SetBody("nope")
		if err := prod.Send(ex); err == nil {
			t.Errorf("expected CamelFileName %q to be rejected", name)
		}
	}

	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil.txt")); err == nil {
		t.Error("traversal write escaped the endpoint directory")
	}
}

func TestFileProducer_AllowsNestedRelativeCamelFileName(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir)
	if err != nil {
		t.Fatal(err)
	}
	prod, err := ep.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}

	ex := gocamel.NewExchange(context.Background())
	ex.GetIn().SetHeader(gocamel.CamelFileName, filepath.Join("sub", "ok.txt"))
	ex.SetBody("nested ok")
	if err := prod.Send(ex); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "sub", "ok.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "nested ok" {
		t.Errorf("got %q, want %q", got, "nested ok")
	}
}

type testDoneSync struct {
	done chan struct{}
}

func (s *testDoneSync) OnComplete(e *gocamel.Exchange) { close(s.done) }
func (s *testDoneSync) OnFailure(e *gocamel.Exchange)  { close(s.done) }

func TestFileConsumer_ReadLockRename(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?readLock=rename")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		body := string(ex.GetIn().GetBody().([]byte))
		if body != "rename-data" {
			t.Errorf("got %q, want 'rename-data'", body)
		}
		ex.AddSynchronization(&testDoneSync{done: done})
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer consumer.Stop()

	// Publish a fully written file: rename/marker locks do not wait for a
	// writer that still holds an open file descriptor.
	staged := filepath.Join(t.TempDir(), "renametest.txt")
	if err := os.WriteFile(staged, []byte("rename-data"), 0644); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(dir, "renametest.txt")
	if err := os.Rename(staged, filePath); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for exchange with readLock=rename")
	}

	// Ensure lock file is cleaned up and original file is restored
	if _, err := os.Stat(filePath + ".camelExclusiveReadLock"); !os.IsNotExist(err) {
		t.Errorf("lock file was not cleaned up: %v", err)
	}
	if _, err := os.Stat(filePath); err != nil {
		t.Errorf("original file was not restored: %v", err)
	}
}

func TestFileConsumer_ReadLockMarkerFile(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?readLock=markerFile")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		body := string(ex.GetIn().GetBody().([]byte))
		if body != "marker-data" {
			t.Errorf("got %q, want 'marker-data'", body)
		}
		ex.AddSynchronization(&testDoneSync{done: done})
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer consumer.Stop()

	// Publish a fully written file: rename/marker locks do not wait for a
	// writer that still holds an open file descriptor.
	staged := filepath.Join(t.TempDir(), "markertest.txt")
	if err := os.WriteFile(staged, []byte("marker-data"), 0644); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(dir, "markertest.txt")
	if err := os.Rename(staged, filePath); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for exchange with readLock=markerFile")
	}

	// Ensure marker file was deleted after processing
	if _, err := os.Stat(filePath + ".camelLock"); !os.IsNotExist(err) {
		t.Errorf("marker file was not deleted: %v", err)
	}
}

func TestFileConsumer_IngestsExistingDirectoryFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "already.txt"), []byte("preexisting"), 0644); err != nil {
		t.Fatal(err)
	}

	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?readLock=none")
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan []byte, 1)
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		body, _ := ex.GetBody().([]byte)
		received <- body
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer consumer.Stop()

	select {
	case got := <-received:
		if string(got) != "preexisting" {
			t.Errorf("got %q, want preexisting", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for preexisting file")
	}
}

func waitForStableFile(ctx context.Context, path string, timeout, interval time.Duration) bool {
	return gocamel.WaitForStable(ctx, func() (int64, time.Time, error) {
		info, err := os.Stat(path)
		if err != nil {
			return 0, time.Time{}, err
		}
		return info.Size(), info.ModTime(), nil
	}, timeout, interval, 0, 0)
}

func TestFileEndpoint_RejectsMoveAndMoveFailedTraversal(t *testing.T) {
	c := NewFileComponent()
	dir := t.TempDir()

	for _, uri := range []string{
		"file://" + dir + "?move=../outside",
		"file://" + dir + "?move=sub/../../outside",
		"file://" + dir + "?moveFailed=../failed",
		"file://" + dir + "?moveFailed=a/b/../../../failed",
	} {
		if _, err := c.CreateEndpoint(uri); err == nil {
			t.Errorf("expected CreateEndpoint(%q) to reject path traversal", uri)
		}
	}

	ep, err := c.CreateEndpoint("file://" + dir + "?move=.done&moveFailed=.error")
	if err != nil {
		t.Fatalf("expected valid move/moveFailed to be accepted: %v", err)
	}
	if _, err := ep.CreateConsumer(nil); err != nil {
		t.Fatalf("expected CreateConsumer with valid move/moveFailed to succeed: %v", err)
	}
}

func TestFileConsumer_StopIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?readLock=none")
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Calling Stop multiple times must not panic on closing stopChan twice.
	if err := consumer.Stop(); err != nil {
		t.Fatalf("first Stop failed: %v", err)
	}
	if err := consumer.Stop(); err != nil {
		t.Fatalf("second Stop failed: %v", err)
	}
}

func TestFileConsumer_WatchDirectoryExitsOnContextCancel(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?readLock=none")
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := consumer.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()

	fc := consumer.(*FileConsumer)
	done := make(chan struct{})
	go func() {
		fc.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher goroutine did not exit after context cancellation")
	}
	_ = consumer.Stop()
}

func TestFileConsumer_StopCancelsWaitForStable(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	// Configure readLockMinAge=10s so WaitForStable blocks until cancelled.
	ep, err := c.CreateEndpoint("file://" + dir + "?readLock=changed&readLockTimeout=10s&readLockMinAge=10s&readLockCheckInterval=50ms")
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Trigger an fsnotify Create event so ingest enters WaitForStable.
	if err := os.WriteFile(filepath.Join(dir, "slow.txt"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	if err := consumer.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Stop blocked for %v; expected immediate cancellation of WaitForStable", elapsed)
	}
}

func stopConsumerWithTimeout(t *testing.T, consumer gocamel.Consumer) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- consumer.Stop() }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("Stop deadlocked")
		return nil
	}
}

// TestFileConsumer_StartStopStartStop is the regression test for the
// stopOnce deadlock: Start must be able to run again after Stop and the next
// Stop must close the new watcher.
func TestFileConsumer_StartStopStartStop(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?delay=10")
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		if err := consumer.Start(context.Background()); err != nil {
			t.Fatalf("Start #%d: %v", i, err)
		}
		if err := stopConsumerWithTimeout(t, consumer); err != nil {
			t.Fatalf("Stop #%d: %v", i, err)
		}
	}
}

// TestFileConsumer_ConcurrentStartStop ensures a Stop racing a Start is not
// lost: the consumer must not keep a watcher running after Stop returns.
func TestFileConsumer_ConcurrentStartStop(t *testing.T) {
	dir := t.TempDir()
	c := NewFileComponent()
	ep, err := c.CreateEndpoint("file://" + dir + "?delay=10")
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 10; i++ {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = consumer.Start(context.Background())
		}()
		go func() {
			defer wg.Done()
			_ = consumer.Stop()
		}()
		wg.Wait()

		if err := stopConsumerWithTimeout(t, consumer); err != nil {
			t.Fatalf("Stop #%d: %v", i, err)
		}
	}
}

func TestFileProducer_FileExistModesAndLifecycle(t *testing.T) {
	c := NewFileComponent()
	dir := t.TempDir()

	// Append mode
	appendURI := "file://" + filepath.Join(dir, "append.txt") + "?fileExist=Append"
	ep, err := c.CreateEndpoint(appendURI)
	if err != nil {
		t.Fatal(err)
	}
	if ep.URI() != appendURI {
		t.Fatalf("got URI %q, want %q", ep.URI(), appendURI)
	}
	prod, err := ep.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}
	if err := prod.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer prod.Stop()

	for _, part := range []string{"hello ", "world"} {
		ex := gocamel.NewExchange(context.Background())
		ex.SetBody([]byte(part))
		if err := prod.Send(ex); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, "append.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello world" {
		t.Fatalf("got %q, want %q", got, "hello world")
	}

	// Fail mode on existing file
	target := filepath.Join(dir, "exist.txt")
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	failEp, err := c.CreateEndpoint("file://" + target + "?fileExist=Fail")
	if err != nil {
		t.Fatal(err)
	}
	failProd, err := failEp.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}
	exFail := gocamel.NewExchange(context.Background())
	exFail.SetBody("overwrite")
	if err := failProd.Send(exFail); err == nil {
		t.Fatal("expected Fail mode to return error when file exists")
	}

	// Ignore mode on existing file preserves original content
	ignEp, err := c.CreateEndpoint("file://" + target + "?fileExist=Ignore")
	if err != nil {
		t.Fatal(err)
	}
	ignProd, err := ignEp.CreateProducer()
	if err != nil {
		t.Fatal(err)
	}
	exIgn := gocamel.NewExchange(context.Background())
	exIgn.SetBody("overwrite")
	if err := ignProd.Send(exIgn); err != nil {
		t.Fatal(err)
	}
	gotExist, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotExist) != "original" {
		t.Fatalf("Ignore mode modified existing file: got %q, want %q", gotExist, "original")
	}
}

// recorder keeps the CamelFileName and the body of the consumed files.
type recorder struct {
	mu    sync.Mutex
	files map[string]string
}

func (r *recorder) Process(exchange *gocamel.Exchange) error {
	name, _ := exchange.GetHeaderAsString(gocamel.CamelFileName)
	body := gocamel.FormatValue(exchange.GetIn().GetBody())
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.files == nil {
		r.files = make(map[string]string)
	}
	r.files[name] += body
	return nil
}

func (r *recorder) snapshot() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.files)
}

func startConsumer(t *testing.T, uri string, processor gocamel.Processor) {
	t.Helper()
	ep, err := NewFileComponent().CreateEndpoint(uri)
	require.NoError(t, err)
	consumer, err := ep.CreateConsumer(processor)
	require.NoError(t, err)
	require.NoError(t, consumer.Start(t.Context()))
	t.Cleanup(func() { _ = consumer.Stop() })
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestFileEndpoint_OpaqueRelativePath(t *testing.T) {
	t.Chdir(t.TempDir())
	for uri, want := range map[string]string{
		"file:errors/":            "errors",
		"file:errors/?move=.done": "errors",
		"file:in%20box/sub":       "in box/sub",
	} {
		ep, err := NewFileComponent().CreateEndpoint(uri)
		require.NoError(t, err, uri)
		assert.Equal(t, filepath.FromSlash(want), ep.(*FileEndpoint).path, uri)
	}
	_, err := NewFileComponent().CreateEndpoint("file:../errors")
	require.Error(t, err)

	ep, err := NewFileComponent().CreateEndpoint("file:errors/")
	require.NoError(t, err)
	producer, err := ep.CreateProducer()
	require.NoError(t, err)
	ex := gocamel.NewExchange(t.Context())
	ex.GetIn().SetBody("x")
	ex.GetIn().SetHeader(gocamel.CamelFileName, "a.txt")
	require.NoError(t, producer.Send(ex))
	content, err := os.ReadFile("errors/a.txt")
	require.NoError(t, err)
	assert.Equal(t, "x", string(content))
}

func TestFileEndpoint_RejectsUnknownOptionValues(t *testing.T) {
	for _, query := range []string{"fileExist=Overwrite", "readLock=change"} {
		_, err := NewFileComponent().CreateEndpoint("file:///tmp/x?" + query)
		assert.Error(t, err, query)
	}
}

// A lower-case fileExist used to be ignored, which overwrote the file.
func TestFileProducer_FileExistIgnoresCase(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "old")
	ep, err := NewFileComponent().CreateEndpoint("file://" + dir + "?fileExist=fail")
	require.NoError(t, err)
	producer, err := ep.CreateProducer()
	require.NoError(t, err)
	ex := gocamel.NewExchange(t.Context())
	ex.GetIn().SetBody("new")
	ex.GetIn().SetHeader(gocamel.CamelFileName, "a.txt")
	require.Error(t, producer.Send(ex))
	content, err := os.ReadFile(filepath.Join(dir, "a.txt")) // #nosec G304 -- test file
	require.NoError(t, err)
	assert.Equal(t, "old", string(content))
}

// CamelFileName was the base name: files with the same name in two directories
// overwrote each other when a recursive route copied a tree.
func TestFileConsumer_RecursiveKeepsRelativeNames(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(in, "a", "x.txt"), "A")
	writeFile(t, filepath.Join(in, "b", "x.txt"), "B")
	writeFile(t, filepath.Join(in, "x.txt"), "root")
	ep, err := NewFileComponent().CreateEndpoint("file://" + out)
	require.NoError(t, err)
	producer, err := ep.CreateProducer()
	require.NoError(t, err)

	startConsumer(t, "file://"+in+"?recursive=true&delete=true&include=x.*", gocamel.ProcessorFunc(producer.Send))

	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		for name, want := range map[string]string{"a/x.txt": "A", "b/x.txt": "B", "x.txt": "root"} {
			content, err := os.ReadFile(filepath.Join(out, name)) // #nosec G304 -- test file
			assert.NoError(c, err)
			assert.Equal(c, want, string(content))
			assert.NoFileExists(c, filepath.Join(in, name))
		}
	}, 10*time.Second, 20*time.Millisecond)
}

// The files of a directory created or moved into the watched tree before the
// consumer could watch it were never consumed.
func TestFileConsumer_RecursiveScansNewDirectories(t *testing.T) {
	in, staging := t.TempDir(), t.TempDir()
	for _, name := range []string{"1.txt", "2.txt", "deep/er/3.txt"} {
		writeFile(t, filepath.Join(staging, "batch", name), name)
	}
	files := &recorder{}
	startConsumer(t, "file://"+in+"?recursive=true&noop=true", files)

	require.NoError(t, os.Rename(filepath.Join(staging, "batch"), filepath.Join(in, "batch")))
	want := map[string]string{"batch/1.txt": "1.txt", "batch/2.txt": "2.txt", "batch/deep/er/3.txt": "deep/er/3.txt"}
	assert.Eventually(t, func() bool { return maps.Equal(want, files.snapshot()) }, 10*time.Second, 20*time.Millisecond)

	// The nested directories are watched from now on.
	writeFile(t, filepath.Join(in, "batch", "deep", "er", "late.txt"), "late")
	want["batch/deep/er/late.txt"] = "late"
	assert.Eventually(t, func() bool { return maps.Equal(want, files.snapshot()) }, 10*time.Second, 20*time.Millisecond)
}

// The initial scan ignored the read lock and consumed (then deleted) a file
// that was still being written.
func TestFileConsumer_InitialScanHonoursReadLock(t *testing.T) {
	in := t.TempDir()
	path := filepath.Join(in, "big.txt")
	file, err := os.Create(path) // #nosec G304 -- test file
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	_, err = file.WriteString("0")
	require.NoError(t, err)

	files := &recorder{}
	startConsumer(t, "file://"+in+"?delete=true&readLock=changed&readLockCheckInterval=300ms", files)
	want := "0"
	for range 20 {
		time.Sleep(50 * time.Millisecond) // a slow writer
		_, err = file.WriteString("1")
		require.NoError(t, err)
		want += "1"
	}
	assert.Eventually(t, func() bool { return len(files.snapshot()) > 0 }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, map[string]string{"big.txt": want}, files.snapshot())
}

// A backlog waits for one read lock interval, not for one per file.
func TestFileConsumer_InitialScanSamplesTheBacklogOnce(t *testing.T) {
	in := t.TempDir()
	for i := range 30 {
		writeFile(t, filepath.Join(in, strconv.Itoa(i)), "x")
	}
	files := &recorder{}
	start := time.Now()
	startConsumer(t, "file://"+in+"?noop=true&readLockCheckInterval=500ms", files)
	require.Eventually(t, func() bool { return len(files.snapshot()) == 30 }, 14*time.Second, 20*time.Millisecond)
	assert.Less(t, time.Since(start), 10*time.Second)
}
