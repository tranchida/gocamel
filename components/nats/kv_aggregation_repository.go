package nats

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	gocamel "github.com/tranchida/gocamel"
)

// DefaultKVAggregationBucket is the default JetStream KeyValue bucket name
// created by NewNATSKVAggregationRepositoryFromJetStream.
const DefaultKVAggregationBucket = "camel_aggregations"

// kvPrefixPattern restricts optional key prefixes to valid NATS KV subject
// tokens separated by single dots (no wildcards, spaces, or leading/trailing dots).
var kvPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)

// NATSKVAggregationOptions configures a NATSKVAggregationRepository.
type NATSKVAggregationOptions struct {
	// Prefix isolates correlation keys within a shared KeyValue bucket
	// (e.g. "scannage.correlate"). Must contain only [A-Za-z0-9_-] tokens
	// separated by single dots. Empty stores keys directly at the bucket root.
	Prefix string
	// Bucket is the JetStream KV bucket name used by
	// NewNATSKVAggregationRepositoryFromJetStream (defaults to DefaultKVAggregationBucket).
	Bucket string
	// TTL sets an optional bucket-level expiration when creating a new bucket.
	TTL time.Duration
	// MaxBytes optionally bounds the total bucket size when creating a new bucket.
	MaxBytes int64
}

// NATSKVAggregationRepository is a persistent NATS JetStream KeyValue
// implementation of gocamel.AggregationRepository and
// gocamel.ListableAggregationRepository.
//
// Arbitrary UTF-8 correlation keys (including spaces, dots, slashes, or NATS
// wildcard characters) are encoded reversibly with unpadded base64url so they
// are always valid single NATS KV key tokens and round-trip cleanly through Keys.
type NATSKVAggregationRepository struct {
	kv     jetstream.KeyValue
	prefix string
}

var (
	_ gocamel.AggregationRepository         = (*NATSKVAggregationRepository)(nil)
	_ gocamel.ListableAggregationRepository = (*NATSKVAggregationRepository)(nil)
)

// NewNATSKVAggregationRepository wraps an existing JetStream KeyValue bucket as
// an AggregationRepository.
func NewNATSKVAggregationRepository(kv jetstream.KeyValue, opts ...NATSKVAggregationOptions) (*NATSKVAggregationRepository, error) {
	if kv == nil {
		return nil, errors.New("nats kv aggregation repository: KeyValue bucket must not be nil")
	}
	var cfg NATSKVAggregationOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	prefix := strings.TrimSpace(cfg.Prefix)
	if prefix != "" && !kvPrefixPattern.MatchString(prefix) {
		return nil, fmt.Errorf("nats kv aggregation repository: invalid prefix %q (must match %s)", prefix, kvPrefixPattern)
	}
	return &NATSKVAggregationRepository{
		kv:     kv,
		prefix: prefix,
	}, nil
}

// NewNATSKVAggregationRepositoryFromJetStream opens or creates the configured
// JetStream KeyValue bucket and returns a NATSKVAggregationRepository backed by it.
func NewNATSKVAggregationRepositoryFromJetStream(
	ctx context.Context,
	js jetstream.JetStream,
	opts NATSKVAggregationOptions,
) (*NATSKVAggregationRepository, error) {
	if js == nil {
		return nil, errors.New("nats kv aggregation repository: JetStream context must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	prefix := strings.TrimSpace(opts.Prefix)
	if prefix != "" && !kvPrefixPattern.MatchString(prefix) {
		return nil, fmt.Errorf("nats kv aggregation repository: invalid prefix %q (must match %s)", prefix, kvPrefixPattern)
	}
	bucket := strings.TrimSpace(opts.Bucket)
	if bucket == "" {
		bucket = DefaultKVAggregationBucket
	}
	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{
		Bucket:   bucket,
		TTL:      opts.TTL,
		MaxBytes: opts.MaxBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("nats kv aggregation repository: opening bucket %q: %w", bucket, err)
	}
	return NewNATSKVAggregationRepository(kv, opts)
}

func (r *NATSKVAggregationRepository) encodeKey(correlationKey string) (string, error) {
	if correlationKey == "" {
		return "", errors.New("nats kv aggregation repository: correlation key must not be empty")
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(correlationKey))
	if r.prefix == "" {
		return encoded, nil
	}
	return r.prefix + "." + encoded, nil
}

func (r *NATSKVAggregationRepository) decodeKey(kvKey string) (string, bool) {
	raw := kvKey
	if r.prefix != "" {
		var ok bool
		raw, ok = strings.CutPrefix(kvKey, r.prefix+".")
		if !ok {
			return "", false
		}
	}
	if strings.Contains(raw, ".") {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return "", false
	}
	return string(decoded), true
}

// Add stores or replaces the aggregated exchange for key in NATS KV.
func (r *NATSKVAggregationRepository) Add(ctx context.Context, key string, exchange *gocamel.Exchange) error {
	if ctx == nil {
		ctx = context.Background()
	}
	kvKey, err := r.encodeKey(key)
	if err != nil {
		return err
	}
	payload, err := gocamel.MarshalExchangeData(exchange)
	if err != nil {
		return fmt.Errorf("nats kv aggregation repository: %w", err)
	}
	if _, err := r.kv.Put(ctx, kvKey, payload); err != nil {
		return fmt.Errorf("nats kv aggregation repository: put %q: %w", key, err)
	}
	return nil
}

// Get retrieves the stored exchange for key, or returns (nil, nil) when absent.
func (r *NATSKVAggregationRepository) Get(ctx context.Context, key string) (*gocamel.Exchange, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	kvKey, err := r.encodeKey(key)
	if err != nil {
		return nil, err
	}
	entry, err := r.kv.Get(ctx, kvKey)
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) || errors.Is(err, jetstream.ErrKeyDeleted) {
			return nil, nil
		}
		return nil, fmt.Errorf("nats kv aggregation repository: get %q: %w", key, err)
	}
	ex, err := gocamel.UnmarshalExchangeData(ctx, entry.Value())
	if err != nil {
		return nil, fmt.Errorf("nats kv aggregation repository: decode %q: %w", key, err)
	}
	return ex, nil
}

// Remove purges the stored exchange for key from NATS KV. Removing a missing
// key succeeds cleanly.
func (r *NATSKVAggregationRepository) Remove(ctx context.Context, key string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	kvKey, err := r.encodeKey(key)
	if err != nil {
		return err
	}
	if err := r.kv.Purge(ctx, kvKey); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return fmt.Errorf("nats kv aggregation repository: remove %q: %w", key, err)
	}
	return nil
}

// Keys returns all active correlation keys stored under this repository's prefix.
func (r *NATSKVAggregationRepository) Keys(ctx context.Context) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		lister jetstream.KeyLister
		err    error
	)
	if r.prefix != "" {
		lister, err = r.kv.ListKeysFiltered(ctx, r.prefix+".*")
	} else {
		lister, err = r.kv.ListKeys(ctx)
	}
	if err != nil {
		if errors.Is(err, jetstream.ErrNoKeysFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("nats kv aggregation repository: list keys: %w", err)
	}
	defer func() { _ = lister.Stop() }()

	var keys []string
	for kvKey := range lister.Keys() {
		if orig, ok := r.decodeKey(kvKey); ok {
			keys = append(keys, orig)
		}
	}
	return keys, nil
}
