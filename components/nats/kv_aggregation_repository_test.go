package nats

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gocamel "github.com/tranchida/gocamel"
)

func openTestJetStream(t *testing.T) jetstream.JetStream {
	t.Helper()
	ns := runEmbeddedJetStreamServer(t)
	nc, err := nats.Connect(ns.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	return js
}

func TestNATSKVAggregationRepository_CRUDAndSpecialKeys(t *testing.T) {
	js := openTestJetStream(t)
	ctx := context.Background()

	repo, err := NewNATSKVAggregationRepositoryFromJetStream(ctx, js, NATSKVAggregationOptions{
		Bucket: "test_agg_crud",
		Prefix: "scannage.correlate",
	})
	require.NoError(t, err)

	// Missing key returns (nil, nil)
	got, err := repo.Get(ctx, "does-not-exist")
	require.NoError(t, err)
	assert.Nil(t, got)

	// Empty bucket lists no keys
	keys, err := repo.Keys(ctx)
	require.NoError(t, err)
	assert.Empty(t, keys)

	// Store special keys with spaces, dots, wildcards, accents, and binary payloads.
	specialKey := "Facture 2026 / n°1 * > .v2"
	binBody := []byte{0x25, 0x50, 0x44, 0x46, 0x00, 0x80, 0xff}
	binHeader := []byte{0xde, 0xad, 0xbe, 0xef}

	ex := gocamel.NewExchange(ctx)
	ex.GetIn().SetBody(binBody)
	ex.GetIn().SetHeader("X-Key", specialKey)
	ex.GetIn().SetHeader("X-Bin", binHeader)
	ex.SetProperty("CamelAggregatorSize", 1)
	ex.SetProperty("bigID", int64(9007199254740993))

	require.NoError(t, repo.Add(ctx, specialKey, ex))
	require.NoError(t, repo.Add(ctx, "simple-key", ex))

	// Get preserves binary body, binary header, properties, and large integers.
	loaded, err := repo.Get(ctx, specialKey)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, binBody, loaded.GetIn().GetBody())
	hdrBin, ok := loaded.GetIn().GetHeader("X-Bin")
	require.True(t, ok)
	assert.Equal(t, binHeader, hdrBin)
	size, ok := loaded.GetPropertyAsInt("CamelAggregatorSize")
	require.True(t, ok)
	assert.Equal(t, 1, size)

	// Keys returns exact decoded original correlation keys.
	keys, err = repo.Keys(ctx)
	require.NoError(t, err)
	sort.Strings(keys)
	assert.Equal(t, []string{specialKey, "simple-key"}, keys)

	// Remove purges key and is idempotent.
	require.NoError(t, repo.Remove(ctx, specialKey))
	require.NoError(t, repo.Remove(ctx, specialKey))

	got, err = repo.Get(ctx, specialKey)
	require.NoError(t, err)
	assert.Nil(t, got)

	keys, err = repo.Keys(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"simple-key"}, keys)
}

func TestNATSKVAggregationRepository_PrefixIsolation(t *testing.T) {
	js := openTestJetStream(t)
	ctx := context.Background()

	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: "shared_agg"})
	require.NoError(t, err)

	repoA, err := NewNATSKVAggregationRepository(kv, NATSKVAggregationOptions{Prefix: "medA.route1"})
	require.NoError(t, err)
	repoB, err := NewNATSKVAggregationRepository(kv, NATSKVAggregationOptions{Prefix: "medB.route1"})
	require.NoError(t, err)

	exA := gocamel.NewExchange(ctx)
	exA.GetIn().SetBody("from-A")
	exB := gocamel.NewExchange(ctx)
	exB.GetIn().SetBody("from-B")

	require.NoError(t, repoA.Add(ctx, "same-key", exA))
	require.NoError(t, repoB.Add(ctx, "same-key", exB))

	gotA, err := repoA.Get(ctx, "same-key")
	require.NoError(t, err)
	assert.Equal(t, "from-A", gotA.GetIn().GetBody())

	gotB, err := repoB.Get(ctx, "same-key")
	require.NoError(t, err)
	assert.Equal(t, "from-B", gotB.GetIn().GetBody())

	keysA, err := repoA.Keys(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"same-key"}, keysA)

	require.NoError(t, repoA.Remove(ctx, "same-key"))
	gotB, err = repoB.Get(ctx, "same-key")
	require.NoError(t, err)
	require.NotNil(t, gotB)
	assert.Equal(t, "from-B", gotB.GetIn().GetBody())
}

func TestNATSKVAggregationRepository_AggregatorRestartAndTimeoutRecovery(t *testing.T) {
	js := openTestJetStream(t)
	ctx := context.Background()

	repo, err := NewNATSKVAggregationRepositoryFromJetStream(ctx, js, NATSKVAggregationOptions{
		Bucket: "test_agg_recovery",
		Prefix: "scannage",
	})
	require.NoError(t, err)

	buildRoute := func(camelCtx *gocamel.CamelContext, timeout time.Duration) *gocamel.MockEndpoint {
		camelCtx.AddComponent("direct", gocamel.NewDirectComponent())
		mockComp := gocamel.NewMockComponent()
		camelCtx.AddComponent("mock", mockComp)

		agg := gocamel.NewAggregator(
			func(ex *gocamel.Exchange) string {
				k, _ := ex.GetHeaderAsString("X-Scan-Key")
				return k
			},
			gocamel.NewGroupedMessageAggregationStrategy(),
			repo,
		).SetCompletionSize(2).SetCompletionTimeout(timeout)

		_, err := camelCtx.CreateRouteBuilder().
			From("direct:scan").
			Aggregate(agg).
			To("mock:out").
			Build()
		require.NoError(t, err)

		ep, err := camelCtx.CreateEndpoint("mock:out")
		require.NoError(t, err)
		return ep.(*gocamel.MockEndpoint)
	}

	// Engine 1 receives only the XML half, then stops (simulating crash / leader failover).
	ctx1 := gocamel.NewCamelContext()
	mock1 := buildRoute(ctx1, 5*time.Second)
	require.NoError(t, ctx1.Start())

	ep1, err := ctx1.CreateEndpoint("direct:scan")
	require.NoError(t, err)
	prod1, err := ep1.CreateProducer()
	require.NoError(t, err)

	xmlEx := gocamel.NewExchange(ctx)
	xmlEx.GetIn().SetHeader("X-Scan-Key", "facture-001")
	xmlEx.GetIn().SetHeader("X-Scan-Type", "xml")
	xmlEx.GetIn().SetBody("<doc>1</doc>")
	require.NoError(t, prod1.Send(xmlEx))
	assert.Equal(t, 0, mock1.MessageCount())

	require.NoError(t, ctx1.Stop())

	// Engine 2 takes over with the same NATS KV repo and receives the PDF half -> emits combined pair!
	ctx2 := gocamel.NewCamelContext()
	mock2 := buildRoute(ctx2, 120*time.Millisecond)
	require.NoError(t, ctx2.Start())
	defer func() { _ = ctx2.Stop() }()

	ep2, err := ctx2.CreateEndpoint("direct:scan")
	require.NoError(t, err)
	prod2, err := ep2.CreateProducer()
	require.NoError(t, err)

	pdfEx := gocamel.NewExchange(ctx)
	pdfEx.GetIn().SetHeader("X-Scan-Key", "facture-001")
	pdfEx.GetIn().SetHeader("X-Scan-Type", "pdf")
	pdfEx.GetIn().SetBody("JVBERi0x")
	require.NoError(t, prod2.Send(pdfEx))

	require.Equal(t, 1, mock2.MessageCount())
	list, ok := mock2.Body(0).([]any)
	require.True(t, ok)
	require.Len(t, list, 2)

	// Also verify timeout recovery: persist an orphan group directly, start a 3rd context,
	// and confirm Aggregator.restoreTimeouts emits it once CompletionTimeout elapses.
	orphan := gocamel.NewExchange(ctx)
	orphan.GetIn().SetBody([]any{map[string]any{"body": "<orphan/>", "headers": map[string]any{}}})
	orphan.SetProperty(gocamel.CamelAggregatorSize, 1)
	require.NoError(t, repo.Add(ctx, "orphan-002", orphan))

	ctx3 := gocamel.NewCamelContext()
	mock3 := buildRoute(ctx3, 80*time.Millisecond)
	require.NoError(t, ctx3.Start())
	defer func() { _ = ctx3.Stop() }()

	require.Eventually(t, func() bool {
		return mock3.MessageCount() == 1
	}, 2*time.Second, 20*time.Millisecond)

	keys, err := repo.Keys(ctx)
	require.NoError(t, err)
	assert.Empty(t, keys)
}

func TestNATSKVAggregationRepository_ValidationErrors(t *testing.T) {
	_, err := NewNATSKVAggregationRepository(nil)
	assert.ErrorContains(t, err, "must not be nil")

	_, err = NewNATSKVAggregationRepositoryFromJetStream(context.Background(), nil, NATSKVAggregationOptions{})
	assert.ErrorContains(t, err, "must not be nil")

	js := openTestJetStream(t)
	_, err = NewNATSKVAggregationRepositoryFromJetStream(context.Background(), js, NATSKVAggregationOptions{
		Prefix: "bad..prefix",
	})
	assert.ErrorContains(t, err, "invalid prefix")

	_, err = NewNATSKVAggregationRepositoryFromJetStream(context.Background(), js, NATSKVAggregationOptions{
		Prefix: "bad.*prefix",
	})
	assert.ErrorContains(t, err, "invalid prefix")
}
