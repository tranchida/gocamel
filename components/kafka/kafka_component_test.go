package kafka

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/protocol"
	"github.com/segmentio/kafka-go/protocol/produce"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gocamel "github.com/tranchida/gocamel"
)

func TestKafkaComponent_CreateEndpoint(t *testing.T) {
	component := NewKafkaComponent()

	// URI with brokers, groupId, and partition
	uri := "kafka:orders?brokers=broker1:9092,broker2:9092&groupId=billing-group&partition=2&clientId=test-client"
	endpoint, err := component.CreateEndpoint(uri)
	require.NoError(t, err)

	ke, ok := endpoint.(*KafkaEndpoint)
	require.True(t, ok)
	assert.Equal(t, "orders", ke.topic)
	assert.Equal(t, []string{"broker1:9092", "broker2:9092"}, ke.brokers)
	assert.Equal(t, "billing-group", ke.groupID)
	assert.Equal(t, 2, ke.partition)
	assert.Equal(t, "test-client", ke.clientID)
}

func TestKafkaComponent_DefaultBrokers(t *testing.T) {
	component := NewKafkaComponent()

	endpoint, err := component.CreateEndpoint("kafka:notifications")
	require.NoError(t, err)

	ke, ok := endpoint.(*KafkaEndpoint)
	require.True(t, ok)
	assert.Equal(t, "notifications", ke.topic)
	assert.Equal(t, []string{"localhost:9092"}, ke.brokers)
	assert.Equal(t, -1, ke.partition)
	assert.Empty(t, ke.groupID)
}

func TestKafkaComponent_ProducerLifecycle(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	unusedAddr := ln.Addr().String()
	_ = ln.Close()

	component := NewKafkaComponent()
	endpoint, err := component.CreateEndpoint("kafka:events?brokers=" + unusedAddr)
	require.NoError(t, err)

	producer, err := endpoint.CreateProducer()
	require.NoError(t, err)

	ctx := context.Background()
	err = producer.Start(ctx)
	require.NoError(t, err)

	// Sending without a running broker returns error but doesn't panic
	ex := gocamel.NewExchange(ctx)
	ex.In.SetBody("Hello Kafka")
	ex.In.SetHeader(CamelKafkaKey, "key123")
	ex.In.SetHeader("X-Custom-Header", "custom-value")

	err = producer.Send(ex)
	// Sending should fail since no broker is running locally on 9092
	assert.Error(t, err)

	err = producer.Stop()
	assert.NoError(t, err)
}

func TestKafkaComponent_AllowHeaderOverrideParsing(t *testing.T) {
	component := NewKafkaComponent()

	// Default: allowHeaderOverride is false.
	endpoint, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092")
	require.NoError(t, err)
	assert.False(t, endpoint.(*KafkaEndpoint).allowHeaderOverride)

	// Explicit opt-in.
	endpoint, err = component.CreateEndpoint("kafka:orders?brokers=localhost:9092&allowHeaderOverride=true")
	require.NoError(t, err)
	assert.True(t, endpoint.(*KafkaEndpoint).allowHeaderOverride)
}

func TestKafkaProducer_TopicHeaderRequiresOptIn(t *testing.T) {
	tests := []struct {
		name                string
		allowHeaderOverride bool
		wantTopic           string
	}{
		{name: "without flag the URI topic is used", allowHeaderOverride: false, wantTopic: "orders"},
		{name: "with flag the header topic is used", allowHeaderOverride: true, wantTopic: "payments"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			producer := &KafkaProducer{endpoint: &KafkaEndpoint{
				topic:               "orders",
				allowHeaderOverride: tt.allowHeaderOverride,
			}}

			exchange := gocamel.NewExchange(context.Background())
			exchange.In.SetHeader(CamelKafkaTopic, "payments")

			assert.Equal(t, tt.wantTopic, producer.resolveTopic(exchange))
		})
	}
}

func TestKafkaProducer_KeyHeadersRequireOptIn(t *testing.T) {
	tests := []struct {
		name                string
		allowHeaderOverride bool
		wantKey             []byte
	}{
		{name: "without flag the key headers are ignored", allowHeaderOverride: false, wantKey: nil},
		{name: "with flag the partition key header is used", allowHeaderOverride: true, wantKey: []byte("key123")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			producer := &KafkaProducer{endpoint: &KafkaEndpoint{
				allowHeaderOverride: tt.allowHeaderOverride,
			}}

			exchange := gocamel.NewExchange(context.Background())
			exchange.In.SetHeader(CamelKafkaPartitionKey, "key123")
			exchange.In.SetHeader(CamelKafkaKey, "other")

			assert.Equal(t, tt.wantKey, producer.resolveKey(exchange))
		})
	}
}

func headerKeys(headers []kafka.Header) []string {
	keys := make([]string, 0, len(headers))
	for _, h := range headers {
		keys = append(keys, h.Key)
	}
	return keys
}

func TestKafkaProducer_SensitiveHeadersNotForwarded(t *testing.T) {
	component := NewKafkaComponent()
	endpoint, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092")
	require.NoError(t, err)
	producer := &KafkaProducer{endpoint: endpoint.(*KafkaEndpoint)}

	exchange := gocamel.NewExchange(context.Background())
	exchange.In.SetHeader("Authorization", "Bearer secret-token")
	exchange.In.SetHeader("Cookie", "session=abc")
	exchange.In.SetHeader("Proxy-Authorization", "Basic xyz")
	exchange.In.SetHeader("Set-Cookie", "sid=42")
	exchange.In.SetHeader("WWW-Authenticate", "Basic realm=app")
	exchange.In.SetHeader("tenant-id", "acme")
	exchange.In.SetHeader(CamelKafkaTopic, "payments")
	exchange.In.SetHeader("camelFileName", "../../etc/passwd")

	keys := headerKeys(producer.filterHeaders(exchange))
	assert.Contains(t, keys, "tenant-id")
	assert.NotContains(t, keys, "Authorization")
	assert.NotContains(t, keys, "Cookie")
	assert.NotContains(t, keys, "Proxy-Authorization")
	assert.NotContains(t, keys, "Set-Cookie")
	assert.NotContains(t, keys, "WWW-Authenticate")
	assert.NotContains(t, keys, CamelKafkaTopic, "Camel-prefixed headers must never be forwarded")
	assert.NotContains(t, keys, "camelFileName", "case-insensitive Camel-prefixed headers must never be forwarded")
}

func TestKafkaProducer_ForwardHeadersAllowlist(t *testing.T) {
	component := NewKafkaComponent()
	endpoint, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092&forwardHeaders=tenant-id,%20trace-id")
	require.NoError(t, err)
	producer := &KafkaProducer{endpoint: endpoint.(*KafkaEndpoint)}

	exchange := gocamel.NewExchange(context.Background())
	exchange.In.SetHeader("tenant-id", "acme")
	exchange.In.SetHeader("trace-id", "t-1")
	exchange.In.SetHeader("X-Custom-Header", "custom-value")
	exchange.In.SetHeader("Authorization", "Bearer secret-token")

	headers := producer.filterHeaders(exchange)
	keys := headerKeys(headers)
	assert.Contains(t, keys, "tenant-id")
	assert.Contains(t, keys, "trace-id")
	assert.NotContains(t, keys, "X-Custom-Header", "headers outside the allowlist must be dropped")
	assert.NotContains(t, keys, "Authorization", "sensitive headers stay blocked even in the allowlist")
	for _, h := range headers {
		if h.Key == "tenant-id" {
			assert.Equal(t, "acme", string(h.Value))
		}
	}
}

func TestKafkaConsumer_StopReleasesEndpointRegistration(t *testing.T) {
	component := NewKafkaComponent()
	endpoint, err := component.CreateEndpoint("kafka:test-topic?brokers=localhost:9092&groupId=g")
	require.NoError(t, err)

	consumer, err := endpoint.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	require.NoError(t, err)

	// Attempting to create a second consumer on the same endpoint must fail
	_, err = endpoint.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	assert.Error(t, err)

	// Stopping the first consumer releases it
	assert.NoError(t, consumer.Stop())

	// Can now register another consumer
	_, err = endpoint.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	assert.NoError(t, err)
}

type shutdownOrderReader struct {
	mu        sync.Mutex
	fetched   bool
	closed    bool
	committed []int64
}

func (r *shutdownOrderReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	r.mu.Lock()
	alreadyFetched := r.fetched
	r.fetched = true
	r.mu.Unlock()
	if alreadyFetched {
		<-ctx.Done()
		return kafka.Message{}, ctx.Err()
	}
	return kafka.Message{Topic: "orders", Offset: 42, Value: []byte("in-flight")}, nil
}

func (r *shutdownOrderReader) CommitMessages(ctx context.Context, msgs ...kafka.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("reader already closed before commit")
	}
	r.committed = append(r.committed, msgs[0].Offset)
	return nil
}

func (r *shutdownOrderReader) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return nil
}

func TestKafkaConsumer_StopCommitsInFlightRecordBeforeClosingReader(t *testing.T) {
	component := NewKafkaComponent()
	ep, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092&groupId=billing")
	require.NoError(t, err)

	inFlight := make(chan struct{})
	release := make(chan struct{})
	consumerIface, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error {
		close(inFlight)
		<-release
		return nil
	}))
	require.NoError(t, err)

	consumer := consumerIface.(*KafkaConsumer)
	reader := &shutdownOrderReader{}
	consumer.reader = reader

	require.NoError(t, consumer.Start(context.Background()))
	<-inFlight

	stopDone := make(chan error, 1)
	go func() {
		stopDone <- consumer.Stop()
	}()

	// Give Stop() time to cancel fetch context while processor is still running
	time.Sleep(20 * time.Millisecond)
	close(release)

	select {
	case err := <-stopDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() did not finish")
	}

	reader.mu.Lock()
	defer reader.mu.Unlock()
	assert.Equal(t, []int64{42}, reader.committed, "in-flight processed offset must be committed before reader closes")
	assert.True(t, reader.closed, "reader must be closed after Stop()")
}

func TestKafkaProducer_SharedWriterReferenceCounting(t *testing.T) {
	component := NewKafkaComponent()
	ep, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092")
	require.NoError(t, err)
	ke := ep.(*KafkaEndpoint)

	p1, err := ep.CreateProducer()
	require.NoError(t, err)
	p2, err := ep.CreateProducer()
	require.NoError(t, err)

	ctx := context.Background()
	require.NoError(t, p1.Start(ctx))
	require.NoError(t, p2.Start(ctx))
	assert.Equal(t, 2, ke.writerUsers)
	assert.NotNil(t, ke.writer)

	// Stopping p1 (even twice) must leave the writer open for p2
	require.NoError(t, p1.Stop())
	require.NoError(t, p1.Stop())
	assert.Equal(t, 1, ke.writerUsers)
	assert.NotNil(t, ke.writer)

	// Stopping p2 closes and clears the shared writer
	require.NoError(t, p2.Stop())
	assert.Equal(t, 0, ke.writerUsers)
	assert.Nil(t, ke.writer)
}

func TestKafkaEndpoint_RejectsHugePartitionAndRedactsURI(t *testing.T) {
	component := NewKafkaComponent()

	invalidURIs := []string{
		fmt.Sprintf("kafka:orders?brokers=localhost:9092&partition=%d", math.MaxInt32),
		"kafka:orders?brokers=localhost:9092&partition=999999999999",
		"kafka:orders?brokers=localhost:9092&partition=-1",
		"kafka:orders?brokers=localhost:9092&partition=abc",
	}
	for _, uri := range invalidURIs {
		_, err := component.CreateEndpoint(uri)
		assert.Error(t, err, "expected invalid partition URI to fail: %s", uri)
	}

	// Direct invalid endpoint configuration must fail readerConfig.Validate() cleanly
	// without panicking and without leaving the consumer mutex locked.
	badConsumer := &KafkaConsumer{
		endpoint: &KafkaEndpoint{
			topic:     "orders",
			brokers:   nil,
			partition: math.MaxInt32,
		},
		processor: gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }),
	}
	require.Error(t, badConsumer.Start(context.Background()))
	require.NoError(t, badConsumer.Stop())

	ep, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092&groupId=g&password=super-secret&token=tok-secret")
	require.NoError(t, err)

	redacted := ep.URI()
	assert.NotContains(t, redacted, "super-secret")
	assert.NotContains(t, redacted, "tok-secret")
	assert.Contains(t, redacted, "password=xxxxx")
	assert.Contains(t, redacted, "token=xxxxx")

	_, err = ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	require.NoError(t, err)
	_, err = ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "super-secret")
	assert.NotContains(t, err.Error(), "tok-secret")
}

func TestKafkaProducer_UsesHashBalancerAndClientID(t *testing.T) {
	component := NewKafkaComponent()
	ep, err := component.CreateEndpoint("kafka:orders?brokers=127.0.0.1:9092&groupId=g&clientId=billing-service")
	require.NoError(t, err)
	ke := ep.(*KafkaEndpoint)

	producer, err := ep.CreateProducer()
	require.NoError(t, err)
	require.NoError(t, producer.Start(context.Background()))
	t.Cleanup(func() { _ = producer.Stop() })

	require.NotNil(t, ke.writer)
	hashBalancer, isHash := ke.writer.Balancer.(*kafka.Hash)
	assert.True(t, isHash, "producer writer must use *kafka.Hash balancer for keyed partitioning, got %T", ke.writer.Balancer)
	if isHash {
		p1 := hashBalancer.Balance(kafka.Message{Key: []byte("customer-42")}, 0, 1, 2, 3)
		p2 := hashBalancer.Balance(kafka.Message{Key: []byte("customer-42")}, 0, 1, 2, 3)
		assert.Equal(t, p1, p2)
	}

	transport, ok := ke.writer.Transport.(*kafka.Transport)
	require.True(t, ok, "producer writer must configure *kafka.Transport with clientId, got %T", ke.writer.Transport)
	assert.Equal(t, "billing-service", transport.ClientID)

	consumer, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	require.NoError(t, err)
	require.NoError(t, consumer.Start(context.Background()))
	t.Cleanup(func() { _ = consumer.Stop() })

	kc := consumer.(*KafkaConsumer)
	kr, ok := kc.reader.(*kafka.Reader)
	require.True(t, ok)
	require.NotNil(t, kr.Config().Dialer)
	assert.Equal(t, "billing-service", kr.Config().Dialer.ClientID)
}

type slowCloseReader struct {
	closeStarted chan struct{}
	allowClose   chan struct{}
	once         sync.Once
}

func (r *slowCloseReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	<-ctx.Done()
	return kafka.Message{}, ctx.Err()
}

func (*slowCloseReader) CommitMessages(context.Context, ...kafka.Message) error { return nil }

func (r *slowCloseReader) Close() error {
	r.once.Do(func() { close(r.closeStarted) })
	<-r.allowClose
	return nil
}

func TestKafkaConsumer_StopWaitsBeforeClearingRegistration(t *testing.T) {
	component := NewKafkaComponent()
	ep, err := component.CreateEndpoint("kafka:orders?brokers=localhost:9092&groupId=billing")
	require.NoError(t, err)

	c1Iface, err := ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	require.NoError(t, err)
	c1 := c1Iface.(*KafkaConsumer)
	reader := &slowCloseReader{
		closeStarted: make(chan struct{}),
		allowClose:   make(chan struct{}),
	}
	c1.reader = reader

	require.NoError(t, c1.Start(context.Background()))

	stop1Done := make(chan error, 1)
	go func() {
		stop1Done <- c1.Stop()
	}()

	select {
	case <-reader.closeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("reader.Close() was not reached")
	}

	// Concurrent Stop must wait until the first Stop finishes closing reader and clearing registration.
	stop2Done := make(chan error, 1)
	go func() {
		stop2Done <- c1.Stop()
	}()

	select {
	case <-stop2Done:
		t.Fatal("concurrent Stop returned before first Stop finished closing reader")
	case <-time.After(50 * time.Millisecond):
	}

	// Registration must remain occupied while Stop is still closing reader.
	_, err = ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	assert.Error(t, err, "new consumer must not register while previous consumer Stop is still closing")

	close(reader.allowClose)

	select {
	case err := <-stop1Done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("first Stop did not finish")
	}
	select {
	case err := <-stop2Done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("second Stop did not finish")
	}

	// After Stop completes, registration is cleared.
	_, err = ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
	assert.NoError(t, err)
}

// producing records the produce requests instead of sending them.
type producing struct{ requests chan *produce.Request }

func (r producing) RoundTrip(ctx context.Context, addr net.Addr, request protocol.Message) (protocol.Message, error) {
	if req, ok := request.(*produce.Request); ok {
		r.requests <- req
	}
	return recordingTransport{topics: make(chan string, 1)}.RoundTrip(ctx, addr, request)
}

// Without RequiredAcks the library does not wait for the broker: a message that
// was never stored was reported as sent.
func TestKafkaProducer_WaitsForAcknowledgements(t *testing.T) {
	for query, want := range map[string]int16{
		"":           -1,
		"?acks=all":  -1,
		"?acks=ALL":  -1,
		"?acks=-1":   -1,
		"?acks=one":  1,
		"?acks=none": 0,
	} {
		ep, err := NewKafkaComponent().CreateEndpoint("kafka:orders" + query)
		require.NoError(t, err, query)
		producer, err := ep.CreateProducer()
		require.NoError(t, err)
		require.NoError(t, producer.Start(context.Background()))
		requests := make(chan *produce.Request, 1)
		ep.(*KafkaEndpoint).writer.Transport = producing{requests}
		exchange := gocamel.NewExchange(context.Background())
		exchange.SetBody("x")
		require.NoError(t, producer.Send(exchange))
		assert.Equal(t, want, (<-requests).Acks, query)
		require.NoError(t, producer.Stop())
	}
	_, err := NewKafkaComponent().CreateEndpoint("kafka:orders?acks=some")
	assert.Error(t, err)
}

// Without a group or a partition the library reads partition 0 only: the
// messages of the other partitions were silently ignored.
func TestKafkaConsumer_RequiresGroupOrPartition(t *testing.T) {
	for query, valid := range map[string]bool{
		"":                       false,
		"?brokers=b:9092":        false,
		"?groupId=g":             true,
		"?partition=0":           true,
		"?groupId=g&partition=2": true,
	} {
		ep, err := NewKafkaComponent().CreateEndpoint("kafka:orders" + query)
		require.NoError(t, err, query)
		_, err = ep.CreateConsumer(gocamel.ProcessorFunc(func(*gocamel.Exchange) error { return nil }))
		if valid {
			assert.NoError(t, err, query)
		} else {
			assert.ErrorContains(t, err, "groupId", query)
		}
	}
}

func TestKafkaProducer_BodyAndHeaderValues(t *testing.T) {
	ep, err := NewKafkaComponent().CreateEndpoint("kafka:orders")
	require.NoError(t, err)
	producer, err := ep.CreateProducer()
	require.NoError(t, err)
	require.NoError(t, producer.Start(context.Background()))
	t.Cleanup(func() { _ = producer.Stop() })
	requests := make(chan *produce.Request, 1)
	ep.(*KafkaEndpoint).writer.Transport = producing{requests}

	for _, tc := range []struct {
		body any
		want string
	}{{"text", "text"}, {[]byte("raw"), "raw"}, {float64(12345678), "12345678"}, {strings.NewReader("stream"), "stream"}, {nil, ""}} {
		exchange := gocamel.NewExchange(context.Background())
		exchange.SetBody(tc.body)
		exchange.SetHeader("trace", []byte("abc"))
		require.NoError(t, producer.Send(exchange))
		record, err := (<-requests).Topics[0].Partitions[0].RecordSet.Records.ReadRecord()
		require.NoError(t, err)
		require.NotNil(t, record.Value, "a nil value would delete the key")
		value, err := protocol.ReadAll(record.Value)
		require.NoError(t, err)
		assert.Equal(t, tc.want, string(value))
		require.Len(t, record.Headers, 1)
		assert.Equal(t, "abc", string(record.Headers[0].Value))
	}

	exchange := gocamel.NewExchange(context.Background())
	exchange.SetBody(map[string]any{"a": 1})
	assert.ErrorContains(t, producer.Send(exchange), "unsupported body type")
}
