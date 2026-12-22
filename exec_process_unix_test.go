//go:build unix

package gocamel

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func execProducer(t *testing.T, script, query string) Producer {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script.sh")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700)) // #nosec G306 -- executable test script
	ep, err := NewExecComponent().CreateEndpoint("exec:" + path + query)
	require.NoError(t, err)
	producer, err := ep.CreateProducer()
	require.NoError(t, err)
	return producer
}

func TestExecProducer_TimeoutKillsChildProcesses(t *testing.T) {
	for name, script := range map[string]string{
		"command waits for its child":      "sleep 30 & echo $! > %s; wait",
		"command exits and leaves a child": "sleep 30 & echo $! > %s",
	} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "pid")
			producer := execProducer(t, strings.Replace(script, "%s", pidFile, 1), "?timeout=500")

			start := time.Now()
			err := producer.Send(exchangeWithBody(nil))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Less(t, time.Since(start), 10*time.Second)

			raw, err := os.ReadFile(pidFile) // #nosec G304 -- test file
			require.NoError(t, err)
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			require.NoError(t, err)
			assert.Eventually(t, func() bool {
				if err := syscall.Kill(pid, 0); err != nil {
					return true
				}
				// Killed but not reaped yet: in a container without an init
				// process, an orphan stays a zombie.
				stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")) // #nosec G304 -- test file
				return err == nil && strings.Contains(string(stat), ") Z ")
			}, 5*time.Second, 20*time.Millisecond, "the child process is still running")
		})
	}
}

func TestExecProducer_StdinFromBody(t *testing.T) {
	producer := execProducer(t, "cat", "")
	for _, tc := range []struct {
		body any
		want string
	}{
		{"text", "text"},
		{[]byte("bytes"), "bytes"},
		{strings.NewReader("stream"), "stream"},
		{42, "42"},
		{map[string]any{"a": 1}, ""},
		{nil, ""},
	} {
		ex := exchangeWithBody(tc.body)
		require.NoError(t, producer.Send(ex), "%T", tc.body)
		assert.Equal(t, tc.want, ex.GetOut().GetBody(), "%T", tc.body)
	}
}
