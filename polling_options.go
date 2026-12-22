package gocamel

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// FileExistBehavior defines the behavior of the producer when the target file already exists.
// Corresponds to the fileExist option in Apache Camel.
type FileExistBehavior string

const (
	// FileExistOverride overwrites the existing file (default).
	FileExistOverride FileExistBehavior = "Override"
	// FileExistAppend appends content to the existing file.
	FileExistAppend FileExistBehavior = "Append"
	// FileExistFail returns an error if the file already exists.
	FileExistFail FileExistBehavior = "Fail"
	// FileExistIgnore silently ignores writing if the file already exists.
	FileExistIgnore FileExistBehavior = "Ignore"
)

// ReadLockStrategy defines the strategy used by polling file consumers to ensure exclusive
// or stable access before reading a file. Corresponds to the readLock option in Apache Camel.
type ReadLockStrategy string

const (
	// ReadLockNone performs no lock check (default for remote endpoints).
	ReadLockNone ReadLockStrategy = "none"
	// ReadLockChanged waits until file size and modification time stop changing.
	ReadLockChanged ReadLockStrategy = "changed"
	// ReadLockRename attempts to rename the file to an exclusive lock name.
	ReadLockRename ReadLockStrategy = "rename"
	// ReadLockMarkerFile creates and removes a .camelLock marker file.
	ReadLockMarkerFile ReadLockStrategy = "markerFile"
)

// PollingOptions groups the common consumer URI parameters for polling-based consumers
// (FTP, SFTP, SMB, File). Corresponds to Apache Camel's GenericFile consumer options.
type PollingOptions struct {
	// Delay between poll cycles (default: 5s).
	Delay time.Duration
	// InitialDelay before the first poll (default: 1s).
	InitialDelay time.Duration
	// MaxMessagesPerPoll limits the number of files processed per cycle; 0 = unlimited.
	MaxMessagesPerPoll int
	// Noop prevents any post-processing action (delete/move) on the file.
	Noop bool
	// Delete deletes the remote file after successful processing.
	Delete bool
	// Move moves the file to this remote directory after successful processing.
	Move string
	// MoveFailed moves the file to this remote directory in case of processing error.
	MoveFailed string
	// Recursive descends into subdirectories.
	Recursive bool
	// Include is a regex that filenames must satisfy to be processed.
	Include string
	// Exclude is a regex; matching filenames are ignored.
	Exclude string
	// ReadLock specifies the read lock strategy (none, changed, rename, markerFile).
	ReadLock ReadLockStrategy
	// ReadLockTimeout maximum time to wait to acquire the read lock (default: 10s).
	ReadLockTimeout time.Duration
	// ReadLockCheckInterval interval between read lock checks (default: 1s for remote, 100ms for local).
	ReadLockCheckInterval time.Duration
	// ReadLockMinLength minimum file length in bytes required to acquire readLock (default: 0).
	ReadLockMinLength int64
	// ReadLockMinAge minimum file age required to acquire readLock (default: 0).
	ReadLockMinAge time.Duration
	// ReadLockMarkerFile controls whether marker files are used.
	ReadLockMarkerFile bool
}

// ParsePollingOptions reads the polling consumer options from a parsed URI.
func ParsePollingOptions(u *url.URL) PollingOptions {
	opts := PollingOptions{
		Delay:                 5 * time.Second,
		InitialDelay:          1 * time.Second,
		ReadLock:              ParseReadLockStrategy(GetConfigValue(u, "readLock")),
		ReadLockTimeout:       10 * time.Second,
		ReadLockCheckInterval: 1 * time.Second,
		ReadLockMarkerFile:    true,
	}
	if s := GetConfigValue(u, "delay"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			opts.Delay = d
		} else {
			LogWarn("polling options: ignoring invalid or non-positive delay; using default", "value", s)
		}
	}
	if s := GetConfigValue(u, "initialDelay"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d >= 0 {
			opts.InitialDelay = d
		} else {
			LogWarn("polling options: ignoring invalid or negative initialDelay; using default", "value", s)
		}
	}
	if s := GetConfigValue(u, "maxMessagesPerPoll"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			opts.MaxMessagesPerPoll = n
		}
	}
	opts.Noop = strings.EqualFold(GetConfigValue(u, "noop"), "true")
	opts.Delete = strings.EqualFold(GetConfigValue(u, "delete"), "true")
	opts.Move = GetConfigValue(u, "move")
	opts.MoveFailed = GetConfigValue(u, "moveFailed")
	opts.Recursive = strings.EqualFold(GetConfigValue(u, "recursive"), "true")
	opts.Include = GetConfigValue(u, "include")
	opts.Exclude = GetConfigValue(u, "exclude")

	if s := GetConfigValue(u, "readLockTimeout"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			opts.ReadLockTimeout = d
		} else {
			LogWarn("polling options: ignoring invalid or non-positive readLockTimeout; using default", "value", s)
		}
	}
	if s := GetConfigValue(u, "readLockCheckInterval"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			opts.ReadLockCheckInterval = d
		} else {
			LogWarn("polling options: ignoring invalid or non-positive readLockCheckInterval; using default", "value", s)
		}
	} else if s := GetConfigValue(u, "readLockInterval"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			opts.ReadLockCheckInterval = d
		} else {
			LogWarn("polling options: ignoring invalid or non-positive readLockInterval; using default", "value", s)
		}
	}
	if s := GetConfigValue(u, "readLockMinLength"); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
			opts.ReadLockMinLength = n
		}
	}
	if s := GetConfigValue(u, "readLockMinAge"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d >= 0 {
			opts.ReadLockMinAge = d
		} else {
			LogWarn("polling options: ignoring invalid or negative readLockMinAge; using default", "value", s)
		}
	}
	if s := GetConfigValue(u, "readLockMarkerFile"); s != "" {
		opts.ReadLockMarkerFile = strings.EqualFold(s, "true")
	}

	return opts
}

// ValidateFileOptions checks the options of a file-based endpoint (file, ftp,
// sftp, smb) that select a behavior by name: fileExist and readLock. Such
// components call it when an endpoint is created, so that a typo is reported
// instead of selecting another behavior.
func ValidateFileOptions(u *url.URL) error {
	if val := strings.TrimSpace(GetConfigValue(u, "fileExist")); val != "" {
		if _, ok := fileExistByName(val); !ok {
			return fmt.Errorf("invalid fileExist %q: must be Override, Append, Fail or Ignore", val)
		}
	}
	if val := strings.TrimSpace(GetConfigValue(u, "readLock")); val != "" {
		if _, ok := readLockByName(val); !ok {
			return fmt.Errorf("invalid readLock %q: must be none, changed, rename or markerFile", val)
		}
	}
	return nil
}

// ParseReadLockStrategy parses the readLock query parameter value. An unknown
// value gives ReadLockNone; ValidateFileOptions reports it.
func ParseReadLockStrategy(val string) ReadLockStrategy {
	strategy, ok := readLockByName(val)
	if !ok && strings.TrimSpace(val) != "" {
		LogWarn("polling options: ignoring unknown readLock; files are read without a lock", "value", val)
	}
	return strategy
}

func readLockByName(val string) (ReadLockStrategy, bool) {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "changed":
		return ReadLockChanged, true
	case "rename":
		return ReadLockRename, true
	case "markerfile":
		return ReadLockMarkerFile, true
	case "none":
		return ReadLockNone, true
	default:
		return ReadLockNone, false
	}
}

// ParseFileExist reads the producer fileExist option from a parsed URI,
// ignoring its case. It returns FileExistOverride if the option is absent. An
// unknown value gives FileExistFail, which never destroys a file;
// ValidateFileOptions reports it.
func ParseFileExist(u *url.URL) FileExistBehavior {
	val := strings.TrimSpace(GetConfigValue(u, "fileExist"))
	if val == "" {
		return FileExistOverride
	}
	behavior, ok := fileExistByName(val)
	if !ok {
		LogWarn("file options: unknown fileExist; existing files are not overwritten", "value", val)
		return FileExistFail
	}
	return behavior
}

func fileExistByName(val string) (FileExistBehavior, bool) {
	for _, behavior := range []FileExistBehavior{FileExistOverride, FileExistAppend, FileExistFail, FileExistIgnore} {
		if strings.EqualFold(val, string(behavior)) {
			return behavior, true
		}
	}
	return "", false
}

// ParseConnectTimeout reads the connectTimeout from a parsed URI (default: 10s).
func ParseConnectTimeout(u *url.URL) time.Duration {
	if s := GetConfigValue(u, "connectTimeout"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			return d
		}
		LogWarn("polling options: ignoring invalid or non-positive connectTimeout; using default", "value", s)
	}
	return 10 * time.Second
}

// WaitForStable polls a file's metadata via statFn until size and modification
// time remain unchanged across consecutive intervals and satisfy minimum age
// and size constraints, or until timeout or context cancellation occurs.
func WaitForStable(
	ctx context.Context,
	statFn func() (int64, time.Time, error),
	timeout, interval, minAge time.Duration,
	minLength int64,
) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)

	size, modTime, err := statFn()
	if err != nil {
		return false
	}

	hasPreviousSample := false
	var lastSize int64
	var lastMod time.Time

	for {
		if size >= minLength && (minAge <= 0 || time.Since(modTime) >= minAge) {
			if hasPreviousSample && size == lastSize && modTime.Equal(lastMod) {
				return true
			}
			hasPreviousSample = true
			lastSize, lastMod = size, modTime
		} else {
			hasPreviousSample = false
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		sleep := interval
		if remaining < sleep {
			sleep = remaining
		}

		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}

		size, modTime, err = statFn()
		if err != nil {
			return false
		}
	}
}
