package mail

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gocamel "github.com/tranchida/gocamel"
)

func TestFailureLog_FailedMessagesComeLast(t *testing.T) {
	var l failureLog[int]
	ids := []int{1, 2, 3, 4}
	assert.Equal(t, ids, l.order(ids))
	l.record(1, errors.New("x"))
	l.record(2, errors.New("x"))
	assert.Equal(t, []int{3, 4, 1, 2}, l.order(ids))
	l.record(1, errors.New("x"))
	assert.Equal(t, []int{3, 4, 2, 1}, l.order(ids), "the oldest failure is retried first")
	l.record(2, nil)
	assert.Equal(t, []int{2, 3, 4, 1}, l.order(ids))
	assert.Equal(t, []int{1, 2, 3, 4}, ids, "the argument is not modified")
	assert.Equal(t, []int{2}, l.order([]int{2}))
	assert.Empty(t, l.last, "messages that left the mailbox are forgotten")
}

// fakeMailbox is a POP3 server whose sessions, like real ones, only see the
// messages present when they were opened.
type fakeMailbox struct {
	mu          sync.Mutex
	messages    []string // subjects, also used as unique IDs
	noUIDL      bool
	loseDeletes int // number of sessions whose deletions are not committed
}

func (m *fakeMailbox) list() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.messages)
}

func (m *fakeMailbox) add(subject string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, subject)
}

func (m *fakeMailbox) serve(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go m.session(conn)
		}
	}()
	return ln.Addr().String()
}

func (m *fakeMailbox) session(conn net.Conn) {
	defer conn.Close()
	messages := m.list()
	raw := func(subject string) string {
		return "From: a@example.com\r\nSubject: " + subject + "\r\n\r\nbody\r\n"
	}
	var deleted []string
	reader := bufio.NewReader(conn)
	fmt.Fprint(conn, "+OK ready\r\n")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
		n, _ := strconv.Atoi(arg)
		switch command {
		case "USER", "PASS", "NOOP":
			fmt.Fprint(conn, "+OK\r\n")
		case "STAT":
			fmt.Fprintf(conn, "+OK %d 100\r\n", len(messages))
		case "LIST":
			fmt.Fprint(conn, "+OK\r\n")
			for i, subject := range messages {
				fmt.Fprintf(conn, "%d %d\r\n", i+1, len(raw(subject)))
			}
			fmt.Fprint(conn, ".\r\n")
		case "UIDL":
			if m.noUIDL {
				fmt.Fprint(conn, "-ERR not supported\r\n")
				continue
			}
			fmt.Fprint(conn, "+OK\r\n")
			for i, subject := range messages {
				fmt.Fprintf(conn, "%d %s\r\n", i+1, subject)
			}
			fmt.Fprint(conn, ".\r\n")
		case "RETR":
			fmt.Fprintf(conn, "+OK\r\n%s.\r\n", raw(messages[n-1]))
		case "DELE":
			deleted = append(deleted, messages[n-1])
			fmt.Fprint(conn, "+OK\r\n")
		case "QUIT":
			m.mu.Lock()
			if len(deleted) > 0 && m.loseDeletes > 0 {
				m.loseDeletes--
			} else {
				m.messages = slices.DeleteFunc(m.messages, func(s string) bool { return slices.Contains(deleted, s) })
			}
			m.mu.Unlock()
			fmt.Fprint(conn, "+OK bye\r\n")
			return
		default:
			fmt.Fprint(conn, "-ERR\r\n")
		}
	}
}

// pop3Poller returns a function that runs one poll and returns the subjects of
// the messages it routed. Messages named "bad..." fail.
func pop3Poller(t *testing.T, mailbox *fakeMailbox, query string) func() []string {
	t.Helper()
	ep, err := NewMailComponent().CreateEndpoint("pop3://" + mailbox.serve(t) + "?username=u&password=p&" + query)
	require.NoError(t, err)
	var routed []string
	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
		subject, _ := ex.GetHeaderAsString(MailSubject)
		routed = append(routed, subject)
		if strings.HasPrefix(subject, "bad") {
			return errors.New("cannot process")
		}
		return nil
	}))
	require.NoError(t, err)
	pop3 := consumer.(*Pop3Consumer)
	t.Cleanup(pop3.disconnect)
	return func() []string {
		routed = nil
		pop3.poll(context.Background())
		return routed
	}
}

// Without delete=true, every poll processed the whole mailbox again, and the
// session kept open never saw a new message.
func TestPop3Consumer_ProcessesEachMessageOnce(t *testing.T) {
	mailbox := &fakeMailbox{messages: []string{"one", "bad", "two"}}
	poll := pop3Poller(t, mailbox, "")
	assert.Equal(t, []string{"one", "bad", "two"}, poll())
	assert.Equal(t, []string{"bad"}, poll(), "only the failed message is retried")
	mailbox.add("three")
	assert.Equal(t, []string{"three", "bad"}, poll())
	assert.Equal(t, []string{"one", "bad", "two", "three"}, mailbox.list())
}

func TestPop3Consumer_FailedMessagesDoNotStarveOthers(t *testing.T) {
	for _, query := range []string{"fetchSize=1", "fetchSize=1&delete=true"} {
		poll := pop3Poller(t, &fakeMailbox{messages: []string{"bad1", "bad2", "one", "two"}}, query)
		var routed []string
		for range 7 {
			routed = append(routed, poll()...)
		}
		assert.Equal(t, []string{"bad1", "bad2", "one", "two", "bad1", "bad2", "bad1"}, routed, query)
	}
}

// A deletion is only committed by a clean end of the session.
func TestPop3Consumer_LostDeletionIsNotProcessedTwice(t *testing.T) {
	mailbox := &fakeMailbox{messages: []string{"one", "two"}, loseDeletes: 1}
	poll := pop3Poller(t, mailbox, "delete=true")
	assert.Equal(t, []string{"one", "two"}, poll())
	assert.Equal(t, []string{"one", "two"}, mailbox.list())
	assert.Empty(t, poll())
	assert.Empty(t, mailbox.list())
}

func TestPop3Consumer_ServerWithoutUIDL(t *testing.T) {
	poll := pop3Poller(t, &fakeMailbox{messages: []string{"one", "two"}, noUIDL: true}, "")
	assert.Equal(t, []string{"one", "two"}, poll())
	assert.Equal(t, []string{"one", "two"}, poll())
}

// imapWithUnseen returns a consumer connected to a server holding the unseen
// messages uids, and the UIDs of the messages it routes. UIDs under 10 fail.
func imapWithUnseen(t *testing.T, fetchSize int, uids ...string) (*MailConsumer, *[]string) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	go func() {
		fmt.Fprint(server, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
		reader := bufio.NewReader(server)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			f := strings.Fields(line)
			tag, command := f[0], strings.ToUpper(f[1])
			if command == "UID" {
				command = strings.ToUpper(f[2])
			}
			switch command {
			case "SEARCH":
				fmt.Fprintf(server, "* SEARCH %s\r\n", strings.Join(uids, " "))
			case "FETCH":
				raw := "Subject: " + f[3] + "\r\n\r\nbody\r\n"
				fmt.Fprintf(server, "* 1 FETCH (UID %s FLAGS () RFC822.SIZE %d BODY[] {%d}\r\n%s)\r\n", f[3], len(raw), len(raw), raw)
			case "STORE":
				uids = slices.DeleteFunc(uids, func(uid string) bool { return uid == f[3] })
			}
			fmt.Fprintf(server, "%s OK done\r\n", tag)
		}
	}()

	var routed []string
	c := &MailConsumer{
		endpoint: &MailEndpoint{folderName: "INBOX", unseen: true, peek: true, fetchSize: fetchSize, connectionTimeout: 5 * time.Second},
		stopChan: make(chan struct{}),
		client:   imapclient.New(client, nil),
		conn:     client,
		processor: gocamel.ProcessorFunc(func(ex *gocamel.Exchange) error {
			subject, _ := ex.GetHeaderAsString(MailSubject)
			routed = append(routed, subject)
			if len(subject) == 1 {
				return errors.New("cannot process")
			}
			return nil
		}),
	}
	t.Cleanup(func() { _ = c.client.Close() })
	return c, &routed
}

func TestMailConsumer_FailedMessagesDoNotStarveOthers(t *testing.T) {
	c, routed := imapWithUnseen(t, 2, "1", "2", "10", "11", "12")
	for range 4 {
		c.poll(context.Background())
	}
	assert.Equal(t, []string{"1", "2", "10", "11", "12", "1", "2", "1"}, *routed)
}

// In IDLE mode the messages beyond fetchSize waited for the next notification.
func TestMailConsumer_IdleProcessesBeyondFetchSize(t *testing.T) {
	c, routed := imapWithUnseen(t, 2, "1", "10", "11", "12", "13", "14")
	require.NoError(t, c.processNewMessages(context.Background()))
	assert.Equal(t, []string{"1", "10", "11", "12", "13", "14"}, *routed)

	c, routed = imapWithUnseen(t, 2, "1", "2", "3")
	require.NoError(t, c.processNewMessages(context.Background()))
	assert.Equal(t, []string{"1", "2", "3"}, *routed, "failing messages are not retried in a loop")
}
