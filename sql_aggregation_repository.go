package gocamel

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// tableNamePattern is the allowlist for table identifiers spliced into SQL DDL
// and DML statements. Identifiers cannot be bound as parameters, so the table
// name must be a strict identifier (optionally schema-qualified with dots).
var tableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// SQLAggregationRepository is a SQL-based implementation of AggregationRepository.
type SQLAggregationRepository struct {
	db        *sql.DB
	tableName string
	// initErr holds a misconfiguration error surfaced on first use: the table
	// name is validated once at construction so a bad identifier never reaches
	// the database (it is spliced into every statement).
	initErr error
	// UseDollarParam uses dollar parameters (true for PostgreSQL $1, $2; false for MySQL/SQLite ?, ?)
	UseDollarParam bool
}

// SQLAggregationOptions contains the options for configuring SQLAggregationRepository.
type SQLAggregationOptions struct {
	TableName      string
	UseDollarParam bool
}

// ExchangeData is used to serialize the Exchange content to JSON.
type ExchangeData struct {
	Body       any            `json:"body"`
	Headers    map[string]any `json:"headers"`
	Properties map[string]any `json:"properties"`
	Created    time.Time      `json:"created"`
	Modified   time.Time      `json:"modified"`
	// Binary lists the values that were a []byte, which JSON can only store as
	// a base64 string: "body", "header:<name>" or "property:<name>". Rows
	// written before this field existed do not have it.
	Binary []string `json:"binary,omitempty"`
}

const (
	binaryBody           = "body"
	binaryHeaderPrefix   = "header:"
	binaryPropertyPrefix = "property:"
)

// markBinary records which values are a []byte.
func (d *ExchangeData) markBinary() {
	d.Binary = nil
	if b, ok := d.Body.([]byte); ok && b != nil {
		d.Binary = append(d.Binary, binaryBody)
	}
	for name, value := range d.Headers {
		if b, ok := value.([]byte); ok && b != nil {
			d.Binary = append(d.Binary, binaryHeaderPrefix+name)
		}
	}
	for name, value := range d.Properties {
		if b, ok := value.([]byte); ok && b != nil {
			d.Binary = append(d.Binary, binaryPropertyPrefix+name)
		}
	}
}

// decodeExchangeData parses a stored row and restores what plain JSON loses:
// the []byte values and the integers a float64 cannot represent.
func decodeExchangeData(raw []byte) (*ExchangeData, error) {
	var data ExchangeData
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return nil, err
	}
	var err error
	if data.Body, err = exactJSONNumbers(data.Body); err != nil {
		return nil, err
	}
	for _, values := range []map[string]any{data.Headers, data.Properties} {
		if _, err := exactJSONNumbers(values); err != nil {
			return nil, err
		}
	}

	decode := func(what string, value any) (any, error) {
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("binary %s is stored as %T", what, value)
		}
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Errorf("binary %s: %w", what, err)
		}
		return decoded, nil
	}
	for _, entry := range data.Binary {
		if entry == binaryBody {
			if data.Body, err = decode(entry, data.Body); err != nil {
				return nil, err
			}
			continue
		}
		values := data.Headers
		name, ok := strings.CutPrefix(entry, binaryHeaderPrefix)
		if !ok {
			if name, ok = strings.CutPrefix(entry, binaryPropertyPrefix); !ok {
				return nil, fmt.Errorf("unknown binary value %q", entry)
			}
			values = data.Properties
		}
		value, err := decode(entry, values[name])
		if err != nil {
			return nil, err
		}
		values[name] = value
	}
	return &data, nil
}

// NewSQLAggregationRepository creates a new SQLAggregationRepository instance.
func NewSQLAggregationRepository(db *sql.DB, opts SQLAggregationOptions) *SQLAggregationRepository {
	tableName := opts.TableName
	if tableName == "" {
		tableName = "camel_aggregations"
	}
	repo := &SQLAggregationRepository{
		db:             db,
		tableName:      tableName,
		UseDollarParam: opts.UseDollarParam,
	}
	// SECURITY: the table name is spliced into every statement (identifiers
	// cannot be bound as parameters). It comes from developer configuration, but
	// validating it here prevents a bad or multi-tenant-derived name from being
	// interpolated into SQL.
	if !tableNamePattern.MatchString(tableName) {
		repo.initErr = fmt.Errorf("invalid aggregation table name %q: must match %s", tableName, tableNamePattern)
	}
	return repo
}

// InitDB creates the table if it doesn't exist.
func (r *SQLAggregationRepository) InitDB(ctx context.Context) error {
	if r.initErr != nil {
		return r.initErr
	}
	query := fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s (
			correlation_key VARCHAR(255) PRIMARY KEY,
			exchange_data TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)
	`, r.tableName)
	_, err := r.db.ExecContext(ctx, query)
	return err
}

// MarshalExchangeData serializes an Exchange into JSON while preserving []byte
// bodies, headers, and properties so persistent repositories (SQL, NATS KV,
// etc.) can round-trip binary payloads losslessly.
func MarshalExchangeData(exchange *Exchange) ([]byte, error) {
	if exchange == nil {
		return nil, fmt.Errorf("exchange must not be nil")
	}
	data := ExchangeData{
		Body:       exchange.GetIn().GetBody(),
		Headers:    exchange.GetIn().GetHeaders(),
		Properties: exchange.GetProperties(),
		Created:    exchange.Created,
		Modified:   exchange.Modified,
	}
	data.markBinary()
	jsonData, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal exchange data: %w", err)
	}
	return jsonData, nil
}

// UnmarshalExchangeData reconstructs an Exchange serialized by MarshalExchangeData,
// restoring []byte values and exact large integers that plain JSON decoding loses.
func UnmarshalExchangeData(ctx context.Context, raw []byte) (*Exchange, error) {
	data, err := decodeExchangeData(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal exchange data: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	exchange := NewExchange(ctx)
	exchange.GetIn().SetBody(data.Body)
	exchange.GetIn().SetHeaders(data.Headers)
	exchange.SetProperties(data.Properties)
	exchange.Created = data.Created
	exchange.Modified = data.Modified
	return exchange, nil
}

// Add adds or updates an exchange in the repository.
func (r *SQLAggregationRepository) Add(ctx context.Context, key string, exchange *Exchange) error {
	if r.initErr != nil {
		return r.initErr
	}
	jsonData, err := MarshalExchangeData(exchange)
	if err != nil {
		return err
	}

	var query string
	if r.UseDollarParam {
		query = fmt.Sprintf(`
			INSERT INTO %s (correlation_key, exchange_data)
			VALUES ($1, $2)
			ON CONFLICT(correlation_key) DO UPDATE SET exchange_data = $2
		`, r.tableName)
	} else {
		// Compatible with SQLite and MySQL (ON DUPLICATE KEY UPDATE or REPLACE INTO)
		// We use REPLACE INTO for SQLite for simplicity and broad compatibility within the scope of this clone.
		// For true multi-DB production support, a finer abstraction would be needed.
		query = fmt.Sprintf(`
			REPLACE INTO %s (correlation_key, exchange_data)
			VALUES (?, ?)
		`, r.tableName)
	}

	_, err = r.db.ExecContext(ctx, query, key, string(jsonData))
	return err
}

// Get retrieves an exchange by its correlation key.
func (r *SQLAggregationRepository) Get(ctx context.Context, key string) (*Exchange, error) {
	if r.initErr != nil {
		return nil, r.initErr
	}
	var query string
	if r.UseDollarParam {
		query = fmt.Sprintf("SELECT exchange_data FROM %s WHERE correlation_key = $1", r.tableName)
	} else {
		query = fmt.Sprintf("SELECT exchange_data FROM %s WHERE correlation_key = ?", r.tableName)
	}

	row := r.db.QueryRowContext(ctx, query, key)
	var jsonData string
	err := row.Scan(&jsonData)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // Not found
		}
		return nil, fmt.Errorf("failed to fetch exchange data: %w", err)
	}

	return UnmarshalExchangeData(ctx, []byte(jsonData))
}

// Remove removes an exchange from the repository.
func (r *SQLAggregationRepository) Remove(ctx context.Context, key string) error {
	if r.initErr != nil {
		return r.initErr
	}
	var query string
	if r.UseDollarParam {
		query = fmt.Sprintf("DELETE FROM %s WHERE correlation_key = $1", r.tableName)
	} else {
		query = fmt.Sprintf("DELETE FROM %s WHERE correlation_key = ?", r.tableName)
	}

	_, err := r.db.ExecContext(ctx, query, key)
	return err
}

// Keys returns the correlation keys of the stored groups.
func (r *SQLAggregationRepository) Keys(ctx context.Context) ([]string, error) {
	if r.initErr != nil {
		return nil, r.initErr
	}
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf("SELECT correlation_key FROM %s", r.tableName))
	if err != nil {
		return nil, fmt.Errorf("failed to list aggregation keys: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("failed to scan aggregation key: %w", err)
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}
