package gocamel

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
)

// XSDValidatorProcessor validates the XML payload of each exchange against
// an XML Schema. On failure it returns an *XSDValidationError, which matches
// ErrSchemaValidation and ErrValidationFailed with errors.Is, so OnException
// and error handlers can react to it.
type XSDValidatorProcessor struct {
	schema     *XSDSchema
	headerName string
	err        error
}

// XSDValidatorOption configures an XSDValidatorProcessor.
type XSDValidatorOption func(*XSDValidatorProcessor)

// XSDValidateHeader validates the XML held in the given header instead of the body.
func XSDValidateHeader(name string) XSDValidatorOption {
	return func(p *XSDValidatorProcessor) { p.headerName = name }
}

// NewXSDValidator creates a processor validating against a compiled schema.
func NewXSDValidator(schema *XSDSchema, opts ...XSDValidatorOption) *XSDValidatorProcessor {
	p := &XSDValidatorProcessor{schema: schema}
	if schema == nil {
		p.err = fmt.Errorf("xsd validator: schema is nil")
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// Validate implements Validator (build-time checks).
func (p *XSDValidatorProcessor) Validate() error {
	return p.err
}

// Process implements Processor.
func (p *XSDValidatorProcessor) Process(exchange *Exchange) error {
	if p.err != nil {
		return p.err
	}
	if exchange == nil {
		return fmt.Errorf("xsd validator: exchange is nil")
	}
	var source any
	if p.headerName != "" {
		v, ok := exchange.GetIn().GetHeader(p.headerName)
		if !ok {
			return fmt.Errorf("%w: header %q not found", ErrSchemaValidation, p.headerName)
		}
		source = v
	} else {
		body, err := cacheStreamBody(exchange.GetIn())
		if err != nil {
			return fmt.Errorf("%w: %w", ErrSchemaValidation, err)
		}
		if body == nil {
			return fmt.Errorf("%w: message body is nil", ErrSchemaValidation)
		}
		source = body
	}
	return p.schema.Validate(source)
}

// ValidateXSD adds a step validating the message body against the XML Schema
// file at schemaPath (loaded once, when the route is built). Included and
// imported schemas must be in the same directory tree.
//
// Example:
//
//	From("direct:orders").
//	    ValidateXSD("schemas/order.xsd").
//	    To("direct:valid-orders")
func (b *RouteBuilder) ValidateXSD(schemaPath string, opts ...XSDValidatorOption) *RouteBuilder {
	schema, err := LoadXSDSchema(schemaPath)
	if err != nil {
		b.recordErr(fmt.Errorf("ValidateXSD: %w", err))
		return b
	}
	return b.ValidateXSDSchema(schema, opts...)
}

// ValidateXSDSchema adds a step validating the message body against an
// already compiled schema (for example from LoadXSDSchemaFS with embed.FS).
func (b *RouteBuilder) ValidateXSDSchema(schema *XSDSchema, opts ...XSDValidatorOption) *RouteBuilder {
	p := NewXSDValidator(schema, opts...)
	if err := p.Validate(); err != nil {
		b.recordErr(fmt.Errorf("ValidateXSDSchema: %w", err))
		return b
	}
	b.container.AddProcessor(p)
	return b
}

// ---------- validator: component ----------

// ValidatorComponent implements the "validator" component, which validates
// the message body against an XML Schema:
//
//	validator:path/to/schema.xsd[?headerName=Payload]
//
// The schema is loaded when the endpoint is created. Use
// NewValidatorComponentFS to load schemas from an fs.FS (e.g. embed.FS).
type ValidatorComponent struct {
	fsys fs.FS // nil = operating system files
}

// NewValidatorComponent creates a validator component reading schema files
// from the operating system.
func NewValidatorComponent() *ValidatorComponent {
	return &ValidatorComponent{}
}

// NewValidatorComponentFS creates a validator component reading schemas from fsys.
func NewValidatorComponentFS(fsys fs.FS) *ValidatorComponent {
	return &ValidatorComponent{fsys: fsys}
}

// CreateEndpoint implements Component.
func (c *ValidatorComponent) CreateEndpoint(uri string) (Endpoint, error) {
	u, err := ParseURI(uri)
	if err != nil {
		return nil, fmt.Errorf("invalid validator URI: %w", err)
	}
	schemaPath := u.Opaque
	if schemaPath == "" {
		schemaPath = u.Host + u.Path
	}
	if schemaPath == "" {
		return nil, fmt.Errorf("validator: schema path missing in URI: %s", RedactURI(uri))
	}
	var schema *XSDSchema
	if c.fsys != nil {
		schema, err = LoadXSDSchemaFS(c.fsys, filepath.ToSlash(schemaPath))
	} else {
		schema, err = LoadXSDSchema(schemaPath)
	}
	if err != nil {
		return nil, fmt.Errorf("validator: %w", err)
	}
	var opts []XSDValidatorOption
	if h := u.Query().Get("headerName"); h != "" {
		opts = append(opts, XSDValidateHeader(h))
	}
	return &ValidatorEndpoint{uri: uri, processor: NewXSDValidator(schema, opts...)}, nil
}

// ValidatorEndpoint is a validator: endpoint.
type ValidatorEndpoint struct {
	uri       string
	processor *XSDValidatorProcessor
}

// URI implements Endpoint.
func (e *ValidatorEndpoint) URI() string { return e.uri }

// CreateProducer implements Endpoint.
func (e *ValidatorEndpoint) CreateProducer() (Producer, error) {
	return &ValidatorProducer{endpoint: e}, nil
}

// CreateConsumer returns an error: the validator component is producer-only.
func (e *ValidatorEndpoint) CreateConsumer(Processor) (Consumer, error) {
	return nil, fmt.Errorf("the validator component does not support consumers")
}

// ValidatorProducer validates exchanges sent to a validator: endpoint.
type ValidatorProducer struct {
	endpoint *ValidatorEndpoint
}

// Start implements Producer.
func (p *ValidatorProducer) Start(context.Context) error { return nil }

// Stop implements Producer.
func (p *ValidatorProducer) Stop() error { return nil }

// Send implements Producer.
func (p *ValidatorProducer) Send(exchange *Exchange) error {
	return p.endpoint.processor.Process(exchange)
}
