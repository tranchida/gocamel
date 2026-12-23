package file

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	gocamel "github.com/tranchida/gocamel"
)

// FileComponent represents the File component
type FileComponent struct{}

// NewFileComponent creates a new FileComponent
func NewFileComponent() *FileComponent {
	return &FileComponent{}
}

// CreateEndpoint creates a new endpoint File
func (c *FileComponent) CreateEndpoint(uri string) (gocamel.Endpoint, error) {
	u, err := gocamel.ParseURI(uri)
	if err != nil {
		return nil, err
	}

	if err := gocamel.ValidateFileOptions(u); err != nil {
		return nil, err
	}

	// URI format: file:///path/to/file?options, or file:relative/path?options
	path := u.Path
	if u.Opaque != "" {
		if path, err = url.PathUnescape(u.Opaque); err != nil {
			return nil, fmt.Errorf("invalid file path in URI: %w", err)
		}
	}
	if u.Host != "" && u.Host != "." {
		path = u.Host + path
	}
	if path == "" {
		path = strings.TrimPrefix(uri, "file://")
		if qIdx := strings.Index(path, "?"); qIdx != -1 {
			path = path[:qIdx]
		}
	}
	if path == "" {
		return nil, fmt.Errorf("file path missing in URI: %s", uri)
	}

	// Delegate to the shared validator instead of a local substring test.
	// A plain strings.Contains(path, "..") check also rejects legitimate
	// filenames such as "report..v2.txt"; gocamel.ValidatePath walks the
	// components and only rejects a '..' that actually escapes the base.
	if err := gocamel.ValidatePath(path); err != nil {
		return nil, err
	}
	if move := gocamel.GetConfigValue(u, "move"); move != "" {
		if err := gocamel.ValidatePath(move); err != nil {
			return nil, fmt.Errorf("invalid move path: %w", err)
		}
	}
	if moveFailed := gocamel.GetConfigValue(u, "moveFailed"); moveFailed != "" {
		if err := gocamel.ValidatePath(moveFailed); err != nil {
			return nil, fmt.Errorf("invalid moveFailed path: %w", err)
		}
	}

	return &FileEndpoint{
		uri:       uri,
		url:       u,
		path:      filepath.Clean(path),
		directory: strings.HasSuffix(path, string(filepath.Separator)),
	}, nil
}

// FileEndpoint represents a File endpoint
type FileEndpoint struct {
	directory bool // preserves a trailing separator before path normalization
	uri       string
	url       *url.URL
	path      string
}

// URI returns the endpoint URI
func (e *FileEndpoint) URI() string {
	return e.uri
}

// CreateProducer creates a File producer
func (e *FileEndpoint) CreateProducer() (gocamel.Producer, error) {
	return &FileProducer{
		path:      e.path,
		directory: e.directory,
		fileExist: gocamel.ParseFileExist(e.url),
	}, nil
}

// CreateConsumer creates a File consumer
func (e *FileEndpoint) CreateConsumer(processor gocamel.Processor) (gocamel.Consumer, error) {
	if move := gocamel.GetConfigValue(e.url, "move"); move != "" {
		if err := gocamel.ValidatePath(move); err != nil {
			return nil, fmt.Errorf("invalid move path: %w", err)
		}
	}
	if moveFailed := gocamel.GetConfigValue(e.url, "moveFailed"); moveFailed != "" {
		if err := gocamel.ValidatePath(moveFailed); err != nil {
			return nil, fmt.Errorf("invalid moveFailed path: %w", err)
		}
	}
	maxSeen := DefaultMaxSeenEntries
	if v := gocamel.GetConfigValue(e.url, "maxSeenEntries"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid maxSeenEntries %q: must be a non-negative integer", v)
		}
		maxSeen = n
	}
	return &FileConsumer{
		path:           e.path,
		url:            e.url,
		processor:      processor,
		maxSeenEntries: maxSeen,
	}, nil
}

// DefaultMaxSeenEntries is the default cap on the consumer's dedup map.
//
// The maxSeenEntries URI option bounds how many ingested files the consumer
// remembers to skip duplicate Create+Write events. When the cap is exceeded the
// oldest-remembered entries are evicted first (FIFO by first ingestion), so an
// evicted file that is modified or touched again may be re-ingested. 0 means
// unlimited (the map grows for the consumer's lifetime).
const DefaultMaxSeenEntries = 100_000

// FileProducer represents a File producer
type FileProducer struct {
	directory bool
	path      string
	fileExist gocamel.FileExistBehavior
}

// Start starts the File producer
func (p *FileProducer) Start(ctx context.Context) error {
	return nil
}

// Stop stops the File producer
func (p *FileProducer) Stop() error {
	return nil
}

// Send writes the exchange content to a file according to the fileExist option.
// FileExistFail and FileExistIgnore use O_EXCL for an atomic existence check,
// avoiding the TOCTOU race that a separate os.Stat + os.OpenFile would introduce.
func (p *FileProducer) Send(exchange *gocamel.Exchange) error {
	targetPath := p.path
	info, statErr := os.Stat(targetPath)
	if (statErr == nil && info.IsDir()) || p.directory {
		fileName, ok := exchange.GetIn().GetHeader(gocamel.CamelFileName)
		if !ok || fileName == nil {
			return fmt.Errorf("file producer: %s header is required when endpoint path %q is a directory", gocamel.CamelFileName, p.path)
		}
		name := gocamel.FormatValue(fileName)
		if err := confinedFileName(name); err != nil {
			return err
		}
		targetPath = filepath.Join(targetPath, name)
		if filepath.Clean(targetPath) == filepath.Clean(p.path) {
			return fmt.Errorf("file producer: %s must name a file inside %q, got %q", gocamel.CamelFileName, p.path, name)
		}
	}

	// Confine the write to the endpoint directory: ValidatePath alone accepts
	// "/inbox/../../etc/passwd" (depth never drops below zero on an absolute
	// path) and filepath.Join drops the base when CamelFileName is absolute.
	if err := gocamel.ValidatePathInDir(targetPath, p.path); err != nil {
		return err
	}

	// 0755 is the deliberate default for created parent directories: it keeps
	// produced files reachable by other users/processes (same rationale as the
	// 0644 file mode below) and the effective mode still respects the umask.
	// #nosec G301
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return fmt.Errorf("error creating directory: %w", err)
	}

	body := exchange.GetIn().GetBody()
	if body == nil {
		// Not an empty file: it would silently replace an existing one.
		return fmt.Errorf("unsupported body type: %T", body)
	}
	content, err := gocamel.PayloadBytes(body)
	if err != nil {
		return err
	}

	if p.fileExist == gocamel.FileExistAppend {
		return writeDirect(targetPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, content)
	}

	// Override, Fail and Ignore write a hidden temporary file next to the
	// target and publish it in one step, so a consumer polling the directory
	// never reads a half-written file. Override renames over the target;
	// Fail and Ignore hard-link it, which fails atomically if the target
	// already exists (the O_EXCL semantics without the partial-file window).
	tmpPath, err := writeTemp(targetPath, content)
	if err != nil {
		return err
	}
	defer os.Remove(tmpPath) // no-op after a successful rename

	if p.fileExist == gocamel.FileExistOverride || p.fileExist == "" {
		if err := os.Rename(tmpPath, targetPath); err != nil {
			return fmt.Errorf("error publishing file %s: %w", targetPath, err)
		}
		return nil
	}

	err = os.Link(tmpPath, targetPath)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrExist):
		if p.fileExist == gocamel.FileExistIgnore {
			return nil
		}
		return fmt.Errorf("file already exists: %s", targetPath)
	default:
		// Hard links are unsupported on some filesystems (FAT, some network
		// shares): fall back to an exclusive direct write.
		err := writeDirect(targetPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, content)
		if errors.Is(err, os.ErrExist) {
			if p.fileExist == gocamel.FileExistIgnore {
				return nil
			}
			return fmt.Errorf("file already exists: %s", targetPath)
		}
		return err
	}
}

// tempFileSuffix marks the producer's in-progress files; the consumer skips them.
const tempFileSuffix = ".camelTmp"

// producedFileMode is the mode of produced files. 0644 is the deliberate
// default: produced files are meant to be read by other processes.
const producedFileMode = 0644

// writeTemp writes content to a new hidden temporary file in the directory of
// targetPath and returns its path. The file is fully written and closed (with
// the close error checked) before it is published.
func writeTemp(targetPath string, content []byte) (string, error) {
	dir, base := filepath.Split(targetPath)
	if dir == "" {
		dir = "."
	}
	// CreateTemp opens with O_EXCL, so it never follows a planted symlink.
	tmp, err := os.CreateTemp(dir, "."+base+".*"+tempFileSuffix)
	if err != nil {
		return "", fmt.Errorf("error creating temporary file: %w", err)
	}
	tmpPath := tmp.Name()
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if _, err := tmp.Write(content); err != nil {
		return fail(fmt.Errorf("error writing to file: %w", err))
	}
	if err := tmp.Chmod(producedFileMode); err != nil {
		return fail(fmt.Errorf("error setting file mode: %w", err))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("error closing file: %w", err)
	}
	return tmpPath, nil
}

// writeDirect writes content to path in place (append mode, or the fallback
// when hard links are unavailable). The close error is returned: on network
// filesystems it is where a failed write surfaces.
func writeDirect(path string, flags int, content []byte) error {
	// path was confined by the caller via ValidatePathInDir.
	file, err := confinedOpen(path, flags, producedFileMode) // #nosec G302,G304
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return err
		}
		return fmt.Errorf("error opening file: %w", err)
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("error writing to file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("error closing file: %w", err)
	}
	return nil
}

// FileConsumer represents a File consumer
type fileStamp struct {
	size int64
	mod  time.Time
}

type FileConsumer struct {
	path      string
	url       *url.URL
	processor gocamel.Processor
	watcher   *fsnotify.Watcher
	stopChan  chan struct{}
	wg        sync.WaitGroup
	mu        sync.Mutex
	// transition is non-nil while a Start or Stop is in progress. It serializes
	// the two operations so a Stop racing a Start cannot observe started=false
	// and return before the consumer is fully up (and vice versa). Guarded by mu.
	transition chan struct{}
	cancel     context.CancelFunc
	started    bool
	ignored    map[string]struct{}
	seen       map[string]fileStamp // last ingested size+mtime; skips Create+Write duplicates
	seenOrder  []string             // insertion order of seen keys, oldest first; guarded by mu

	maxSeenEntries int // cap on len(seen); 0 = unlimited
}

// acquireTransition waits for an in-progress Start/Stop and claims the next
// transition. It never holds c.mu while waiting.
func (c *FileConsumer) acquireTransition() {
	for {
		c.mu.Lock()
		if c.transition != nil {
			done := c.transition
			c.mu.Unlock()
			<-done
			continue
		}
		c.transition = make(chan struct{})
		c.mu.Unlock()
		return
	}
}

// releaseTransition publishes the final state and wakes Start/Stop waiters.
func (c *FileConsumer) releaseTransition() {
	c.mu.Lock()
	close(c.transition)
	c.transition = nil
	c.mu.Unlock()
}

func (c *FileConsumer) ignoreNext(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ignored == nil {
		c.ignored = make(map[string]struct{})
	}
	c.ignored[path] = struct{}{}
}

func (c *FileConsumer) checkAndClearIgnored(path string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ignored != nil {
		if _, ok := c.ignored[path]; ok {
			delete(c.ignored, path)
			return true
		}
	}
	return false
}

// Start starts the File consumer. Start and Stop are serialized by
// transition, so a concurrent Stop always tears down the consumer that Start
// has just created instead of returning early.
func (c *FileConsumer) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	c.acquireTransition()
	defer c.releaseTransition()

	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	c.mu.Lock()
	c.cancel = cancel
	c.mu.Unlock()

	resetStart := func() {
		cancel()
		c.mu.Lock()
		c.cancel = nil
		c.watcher = nil
		c.stopChan = nil
		c.mu.Unlock()
	}

	info, err := os.Stat(c.path)
	if err != nil {
		resetStart()
		return fmt.Errorf("error accessing path: %w", err)
	}
	if info.IsDir() {
		if err := c.watchDirectory(ctx); err != nil {
			resetStart()
			return err
		}
	} else if err := c.watchFile(ctx); err != nil {
		resetStart()
		return err
	}

	c.mu.Lock()
	c.started = true
	c.mu.Unlock()
	return nil
}

type fileSynchronization struct {
	consumer   *FileConsumer
	path       string
	lockPath   string
	markerPath string
	noop       bool
	delete     bool
	move       string
	moveFailed string
}

func (s *fileSynchronization) cleanupLock() {
	if s.markerPath != "" {
		_ = os.Remove(s.markerPath)
	}
}

func (s *fileSynchronization) OnComplete(exchange *gocamel.Exchange) {
	defer s.cleanupLock()
	effectivePath := s.path
	if s.lockPath != "" {
		effectivePath = s.lockPath
	}

	if s.noop {
		if s.lockPath != "" {
			if s.consumer != nil {
				s.consumer.ignoreNext(s.path)
			}
			_ = os.Rename(s.lockPath, s.path)
		}
		return
	}
	if s.move != "" {
		if err := moveFilelocal(effectivePath, s.move); err == nil && s.consumer != nil {
			s.consumer.forget(s.path)
		}
	} else if s.delete {
		if err := os.Remove(effectivePath); err == nil || errors.Is(err, os.ErrNotExist) {
			if s.consumer != nil {
				s.consumer.forget(s.path)
			}
		} else {
			gocamel.LogError("error deleting file", "file", effectivePath, "error", err)
		}
	} else if s.lockPath != "" {
		if s.consumer != nil {
			s.consumer.ignoreNext(s.path)
		}
		_ = os.Rename(s.lockPath, s.path)
	}
}

func (s *fileSynchronization) OnFailure(exchange *gocamel.Exchange) {
	if errors.Is(exchange.Error, gocamel.ErrStopRouting) {
		s.OnComplete(exchange)
		return
	}
	defer s.cleanupLock()

	effectivePath := s.path
	if s.lockPath != "" {
		effectivePath = s.lockPath
	}

	if !s.noop && s.moveFailed != "" {
		if err := moveFilelocal(effectivePath, s.moveFailed); err == nil && s.consumer != nil {
			s.consumer.forget(s.path)
		}
	} else if s.lockPath != "" {
		if s.consumer != nil {
			s.consumer.ignoreNext(s.path)
		}
		_ = os.Rename(s.lockPath, s.path)
	}
}

// watchDirectory watches a directory for new files
func (c *FileConsumer) watchDirectory(ctx context.Context) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("error creating watcher: %w", err)
	}
	stopChan := make(chan struct{})
	c.mu.Lock()
	c.watcher = watcher
	c.stopChan = stopChan
	c.mu.Unlock()

	opts := gocamel.ParsePollingOptions(c.url)
	// For local file watching, default interval is 100ms if not explicitly overridden
	if gocamel.GetConfigValue(c.url, "readLockCheckInterval") == "" && gocamel.GetConfigValue(c.url, "readLockInterval") == "" {
		opts.ReadLockCheckInterval = 100 * time.Millisecond
	}
	// For file component watcher, default strategy is "changed" unless explicitly set to "none"
	readLockParam := gocamel.GetConfigValue(c.url, "readLock")
	if readLockParam == "" {
		opts.ReadLock = gocamel.ReadLockChanged
	}

	if err := watcher.Add(c.path); err != nil {
		_ = watcher.Close()
		c.mu.Lock()
		c.watcher = nil
		c.stopChan = nil
		c.mu.Unlock()
		return fmt.Errorf("error adding path to watcher: %w", err)
	}

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() { _ = watcher.Close() }()
		// Snapshot files already in the directory so a consumer started against
		// a non-empty inbox does not wait for a later Create event. It runs
		// here rather than in Start: routing a whole backlog from Start would
		// block the route (and the CamelContext) from starting until done.
		// Events raised meanwhile are queued by the watcher, registered above.
		c.scan(ctx, watcher, c.path, opts)
		for {
			select {
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Op&(fsnotify.Create|fsnotify.Write) == 0 {
					continue
				}
				if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
					// Files may have been created in the new directory before
					// it was watched, and raise no event.
					if opts.Recursive && event.Op&fsnotify.Create != 0 {
						c.scan(ctx, watcher, event.Name, opts)
					}
					continue
				}
				c.ingest(ctx, event.Name, opts, nil)
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				gocamel.LogError("watcher error", "error", err)
			case <-stopChan:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return nil
}

// scan ingests the files already present in the directory root. With the
// recursive option it also watches root and its subdirectories: each is watched
// before it is listed, so that no file falls between the two.
func (c *FileConsumer) scan(ctx context.Context, watcher *fsnotify.Watcher, root string, opts gocamel.PollingOptions) {
	type sample struct {
		path  string
		stamp fileStamp
	}
	var files []sample
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || info == nil {
			return nil
		}
		if !info.IsDir() {
			files = append(files, sample{path, fileStamp{size: info.Size(), mod: info.ModTime()}})
			return nil
		}
		if path == c.path {
			return nil // already watched
		}
		if !opts.Recursive {
			return filepath.SkipDir
		}
		if err := watcher.Add(path); err != nil {
			gocamel.LogWarn("file consumer: cannot watch subdirectory", "directory", path, "error", err)
		}
		return nil
	})
	if len(files) == 0 {
		return
	}

	// The "changed" read lock compares two samples taken readLockCheckInterval
	// apart. The listing is the first one for all the files, so a backlog waits
	// for a single interval and not for one per file.
	if opts.ReadLock == gocamel.ReadLockChanged {
		timer := time.NewTimer(opts.ReadLockCheckInterval)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return
		}
	}
	for _, file := range files {
		if ctx.Err() != nil {
			return
		}
		c.ingest(ctx, file.path, opts, &file.stamp)
	}
}

// relativeName returns the path of a consumed file relative to the endpoint
// directory, with forward slashes: the value of CamelFileName.
func (c *FileConsumer) relativeName(path string) string {
	rel, err := filepath.Rel(c.path, path)
	if err != nil {
		return filepath.Base(path)
	}
	return filepath.ToSlash(rel)
}

// ingest routes the file at path. previous is an earlier sample of the file,
// at least readLockCheckInterval old, or nil if there is none.
func (c *FileConsumer) ingest(ctx context.Context, path string, opts gocamel.PollingOptions, previous *fileStamp) {
	if c.checkAndClearIgnored(path) {
		return
	}
	info, statErr := os.Lstat(path)
	if statErr != nil {
		return
	}
	if info.Mode()&os.ModeSymlink != 0 {
		gocamel.LogWarn("file consumer: skipping symlink", "file", path)
		return
	}
	if !info.Mode().IsRegular() {
		gocamel.LogWarn("file consumer: skipping non-regular file", "file", path)
		return
	}
	if err := gocamel.ValidatePathInDir(path, c.path); err != nil {
		gocamel.LogWarn("file consumer: rejecting path outside directory", "file", path, "error", err)
		return
	}
	if info.Size() > gocamel.DefaultMaxBodySize {
		gocamel.LogWarn("file consumer: skipping oversized file", "file", path, "size", info.Size(), "limit", gocamel.DefaultMaxBodySize)
		return
	}
	filename := filepath.Base(path)
	if strings.HasSuffix(filename, ".camelLock") || strings.HasSuffix(filename, ".camelExclusiveReadLock") ||
		strings.HasSuffix(filename, tempFileSuffix) {
		return
	}
	if !gocamel.MatchFileName(filename, opts.Include, opts.Exclude) {
		return
	}
	// A file sitting in a move/moveFailed directory was put there by this
	// consumer: with recursive=true that directory is watched too, and
	// ingesting it again would process every file twice (or forever).
	if inPostProcessDir(c.path, path, opts.Move) || inPostProcessDir(c.path, path, opts.MoveFailed) {
		return
	}
	if c.alreadySeen(path, info.Size(), info.ModTime()) {
		return
	}

	var lockPath string
	var markerPath string

	switch opts.ReadLock {
	case gocamel.ReadLockChanged:
		stable := previous != nil && previous.size == info.Size() && previous.mod.Equal(info.ModTime()) &&
			info.Size() >= opts.ReadLockMinLength &&
			(opts.ReadLockMinAge <= 0 || time.Since(info.ModTime()) >= opts.ReadLockMinAge)
		if !stable {
			statFn := func() (int64, time.Time, error) {
				fi, err := os.Lstat(path)
				if err != nil {
					return 0, time.Time{}, err
				}
				if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
					return 0, time.Time{}, fmt.Errorf("not a regular file: %s", path)
				}
				return fi.Size(), fi.ModTime(), nil
			}
			if !gocamel.WaitForStable(ctx, statFn, opts.ReadLockTimeout, opts.ReadLockCheckInterval, opts.ReadLockMinAge, opts.ReadLockMinLength) {
				if ctx.Err() != nil {
					return
				}
				gocamel.LogWarn("file did not stabilise before the read lock timeout; skipping",
					"file", path, "timeout", opts.ReadLockTimeout)
				return
			}
		}
	case gocamel.ReadLockRename:
		targetLockPath := path + ".camelExclusiveReadLock"
		if err := os.Rename(path, targetLockPath); err != nil {
			gocamel.LogWarn("could not acquire file rename read lock; skipping", "file", path, "error", err)
			return
		}
		lockPath = targetLockPath
	case gocamel.ReadLockMarkerFile:
		targetMarkerPath := path + ".camelLock"
		if _, err := os.Stat(targetMarkerPath); err == nil {
			return
		}
		mf, err := os.OpenFile(targetMarkerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600) // #nosec G302,G304
		if err != nil {
			gocamel.LogWarn("could not create marker file for file read lock; skipping", "file", path, "error", err)
			return
		}
		_ = mf.Close()
		markerPath = targetMarkerPath
	}

	readPath := path
	if lockPath != "" {
		readPath = lockPath
	}

	content, readInfo, err := readRegularFile(readPath, gocamel.DefaultMaxBodySize)
	if err != nil {
		gocamel.LogError("error reading file", "file", readPath, "error", err)
		if markerPath != "" {
			_ = os.Remove(markerPath)
		}
		if lockPath != "" {
			c.ignoreNext(path)
			if renameErr := os.Rename(lockPath, path); renameErr != nil {
				c.checkAndClearIgnored(path)
				gocamel.LogError("error restoring file after read failure", "src", lockPath, "dest", path, "error", renameErr)
			}
		}
		return
	}

	info = readInfo
	c.remember(path, info.Size(), info.ModTime())

	exchange := gocamel.NewExchange(ctx)
	exchange.SetBody(content)
	exchange.SetHeader(gocamel.CamelFileName, c.relativeName(path))
	exchange.SetHeader(gocamel.CamelFilePath, path)
	exchange.SetHeader(gocamel.CamelFileLength, info.Size())
	exchange.SetHeader(gocamel.CamelFileLastModified, info.ModTime())
	exchange.SetHeader("FileName", c.relativeName(path))
	exchange.SetHeader("FilePath", path)

	exchange.AddSynchronization(&fileSynchronization{
		consumer:   c,
		path:       path,
		lockPath:   lockPath,
		markerPath: markerPath,
		noop:       opts.Noop,
		delete:     opts.Delete,
		move:       opts.Move,
		moveFailed: opts.MoveFailed,
	})

	_ = gocamel.CompleteExchange(exchange, gocamel.ProcessSafely(c.processor, exchange))
}

func (c *FileConsumer) alreadySeen(path string, size int64, mod time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.seen[path]
	return ok && st.size == size && st.mod.Equal(mod)
}

func (c *FileConsumer) remember(path string, size int64, mod time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = make(map[string]fileStamp)
	}
	if _, ok := c.seen[path]; !ok {
		c.seenOrder = append(c.seenOrder, path)
	}
	c.seen[path] = fileStamp{size: size, mod: mod}
	for c.maxSeenEntries > 0 && len(c.seen) > c.maxSeenEntries {
		delete(c.seen, c.seenOrder[0])
		c.seenOrder[0] = ""
		c.seenOrder = c.seenOrder[1:]
	}
}

func (c *FileConsumer) forget(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.seen[path]; !ok {
		return
	}
	delete(c.seen, path)
	for i, p := range c.seenOrder {
		if p == path {
			copy(c.seenOrder[i:], c.seenOrder[i+1:])
			c.seenOrder[len(c.seenOrder)-1] = ""
			c.seenOrder = c.seenOrder[:len(c.seenOrder)-1]
			break
		}
	}
	if len(c.seenOrder) == 0 {
		c.seenOrder = nil
	}
}

// readRegularFile safely reads a regular file up to maxSize bytes without
// following symlinks (Lstat pre-check, confinedOpen with O_NOFOLLOW on Unix,
// f.Stat on the open descriptor, and ReadLimited).
func readRegularFile(path string, maxSize int64) ([]byte, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("error reading file: %w", err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("file consumer: refusing to read symlink %s", path)
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("file consumer: refusing to read non-regular file %s", path)
	}
	if maxSize > 0 && linfo.Size() > maxSize {
		return nil, nil, fmt.Errorf("file consumer: file %s exceeds %d bytes", path, maxSize)
	}

	f, err := confinedOpen(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("error reading file: %w", err)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("error reading file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("file consumer: refusing to read non-regular file %s", path)
	}
	if maxSize > 0 && fi.Size() > maxSize {
		return nil, nil, fmt.Errorf("file consumer: file %s exceeds %d bytes", path, maxSize)
	}

	content, err := gocamel.ReadLimited(f, maxSize)
	if err != nil {
		return nil, nil, fmt.Errorf("error reading file: %w", err)
	}
	return content, fi, nil
}

// watchFile reads and processes a single file, then applies post-processing options.
func (c *FileConsumer) watchFile(ctx context.Context) error {
	opts := gocamel.ParsePollingOptions(c.url)
	filename := filepath.Base(c.path)
	if !gocamel.MatchFileName(filename, opts.Include, opts.Exclude) {
		return nil
	}

	content, info, err := readRegularFile(c.path, gocamel.DefaultMaxBodySize)
	if err != nil {
		return err
	}

	exchange := gocamel.NewExchange(ctx)
	exchange.SetBody(content)
	exchange.SetHeader(gocamel.CamelFileName, filename)
	exchange.SetHeader(gocamel.CamelFilePath, c.path)
	exchange.SetHeader(gocamel.CamelFileLength, info.Size())
	exchange.SetHeader(gocamel.CamelFileLastModified, info.ModTime())
	// Compatibility alias
	exchange.SetHeader("FileName", filename)
	exchange.SetHeader("FilePath", c.path)

	exchange.AddSynchronization(&fileSynchronization{
		path:       c.path,
		noop:       opts.Noop,
		delete:     opts.Delete,
		move:       opts.Move,
		moveFailed: opts.MoveFailed,
	})

	_ = gocamel.CompleteExchange(exchange, gocamel.ProcessSafely(c.processor, exchange))
	return nil
}

// Stop stops the File consumer and waits for the watcher goroutine to exit.
// It is safe to call Stop repeatedly and after a previous Stop/Start cycle.
func (c *FileConsumer) Stop() error {
	c.acquireTransition()
	defer c.releaseTransition()

	c.mu.Lock()
	if !c.started {
		c.mu.Unlock()
		return nil
	}
	cancel := c.cancel
	c.cancel = nil
	stopChan := c.stopChan
	c.stopChan = nil
	watcher := c.watcher
	c.watcher = nil
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if stopChan != nil {
		close(stopChan)
	}
	var err error
	if watcher != nil {
		err = watcher.Close()
	}

	c.wg.Wait()

	c.mu.Lock()
	c.started = false
	c.mu.Unlock()
	return err
}

// resolveMoveDir returns the directory a file is moved to. A relative move or
// moveFailed option is resolved against the directory of the file itself
// (Apache Camel semantics: move=.done sends /data/in/a.txt to
// /data/in/.done/a.txt), not against the working directory of the process.
func resolveMoveDir(src, destDir string) string {
	if filepath.IsAbs(destDir) {
		return filepath.Clean(destDir)
	}
	return filepath.Join(filepath.Dir(src), destDir)
}

// inPostProcessDir reports whether path lies directly in the directory that
// the move (or moveFailed) option moveDir designates relative to rootDir (or
// as an absolute directory). Anchoring relative matching to filepath.Rel(rootDir, dir)
// prevents a watched root whose own name matches moveDir (e.g. "/inbox/.done"
// with move=.done) from suppressing top-level input files.
func inPostProcessDir(rootDir, path, moveDir string) bool {
	if moveDir == "" {
		return false
	}
	dir := filepath.Dir(path)
	if filepath.IsAbs(moveDir) {
		return dir == filepath.Clean(moveDir)
	}
	relMove := filepath.Clean(moveDir)
	if relMove == "." {
		return false
	}
	relDir, err := filepath.Rel(filepath.Clean(rootDir), dir)
	if err != nil || relDir == "." || relDir == ".." || strings.HasPrefix(relDir, ".."+string(filepath.Separator)) {
		return false
	}
	return relDir == relMove || strings.HasSuffix(relDir, string(filepath.Separator)+relMove)
}

// moveFilelocal moves src to destDir, creating the directory if needed.
func moveFilelocal(src, destDir string) error {
	destDir = resolveMoveDir(src, destDir)
	// 0755 is the deliberate default for move directories (see Send).
	// #nosec G301
	if err := os.MkdirAll(destDir, 0755); err != nil {
		gocamel.LogError("error creating directory", "directory", destDir, "error", err)
		return err
	}
	filename := filepath.Base(src)
	filename = strings.TrimSuffix(filename, ".camelExclusiveReadLock")
	dest := filepath.Join(destDir, filename)
	if err := os.Rename(src, dest); err != nil {
		gocamel.LogError("error moving file", "src", src, "dest", dest, "error", err)
		return err
	}
	return nil
}

// confinedFileName rejects a CamelFileName that would escape the endpoint
// directory via filepath.Join: an empty name, an absolute path (Join discards
// the base), or a Windows volume name.
func confinedFileName(name string) error {
	if err := gocamel.ConfineFileName(name); err != nil {
		return fmt.Errorf("CamelFileName: %w", err)
	}
	return nil
}
