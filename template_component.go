package gocamel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Header constants for the template component.
const (
	CamelTemplatePath     = "CamelTemplatePath"     // Template file path (override)
	CamelTemplateEncoding = "CamelTemplateEncoding" // Reserved: template encoding header (only UTF-8 is supported)
	CamelTemplateLocale   = "CamelTemplateLocale"   // Reserved: template locale header (unused by Go html/template)
	CamelTemplatelocal    = "CamelTemplatelocal"    // Deprecated: typo alias of CamelTemplateLocale (unused).
)

// TemplateData groups all data available within a template.
type TemplateData struct {
	// Exchange contains the exchange data.
	Exchange struct {
		ID         string
		Created    time.Time
		Properties map[string]any
	}
	// In contains the input message data.
	In struct {
		Body    any
		Headers map[string]any
	}
	// Headers is an alias for In.Headers (Camel compatibility).
	Headers map[string]any
	// Body is an alias for In.Body (Camel compatibility).
	Body any
}

// maxTemplateCacheEntries caps the number of compiled templates kept by
// TemplateComponent. Cache keys can derive from the CamelTemplatePath header,
// so the cache must not grow without bound.
const maxTemplateCacheEntries = 1024

// TemplateComponent represents the template component
type TemplateComponent struct {
	mu    sync.RWMutex                  // Guards cache.
	cache map[string]*template.Template // Cache of parsed templates, at most maxTemplateCacheEntries entries.
}

// NewTemplateComponent creates a new TemplateComponent
func NewTemplateComponent() *TemplateComponent {
	return &TemplateComponent{
		cache: make(map[string]*template.Template),
	}
}

// CreateEndpoint creates a new template endpoint.
// URI format: template:path/to/file.tmpl[?contentCache=true&allowTemplateFromHeader=true]
func (c *TemplateComponent) CreateEndpoint(uri string) (Endpoint, error) {
	parsedURL, err := ParseURI(uri)
	if err != nil {
		return nil, fmt.Errorf("invalid template URI: %w", err)
	}

	// The path can be in Opaque (after :) or in Path (absolute path).
	// template:path/to/file → Opaque="path/to/file"
	// template:/absolute/path/to/file → Path="/absolute/path/to/file"
	var path string
	if parsedURL.Opaque != "" {
		path = parsedURL.Opaque
	} else if parsedURL.Path != "" {
		path = parsedURL.Path
	}

	if path == "" {
		return nil, fmt.Errorf("template path missing in URI: %s", RedactURI(uri))
	}
	if err := ValidatePath(path); err != nil {
		return nil, fmt.Errorf("invalid template path: %w", err)
	}
	path = filepath.Clean(path)

	endpoint := &TemplateEndpoint{
		uri:       uri,
		path:      path,
		component: c,
	}

	query := parsedURL.Query()

	// Option contentCache: cache the template in memory.
	if val := query.Get("contentCache"); val != "" {
		v, err := parseBool(val)
		if err != nil {
			return nil, fmt.Errorf("invalid contentCache %q: %w", val, err)
		}
		endpoint.contentCache = v
	}

	// Option allowTemplateFromHeader: allow changing the template via header.
	if val := query.Get("allowTemplateFromHeader"); val != "" {
		v, err := parseBool(val)
		if err != nil {
			return nil, fmt.Errorf("invalid allowTemplateFromHeader %q: %w", val, err)
		}
		endpoint.allowTemplateFromHeader = v
	}

	// Option encoding: only UTF-8 is supported by Go's html/template parser.
	if val := query.Get("encoding"); val != "" {
		if !isUTF8Encoding(val) {
			return nil, fmt.Errorf("unsupported template encoding %q: only UTF-8 is supported", val)
		}
	}
	endpoint.encoding = "UTF-8"

	// Option startDelimiter/endDelimiter: custom delimiters.
	if val := query.Get("startDelimiter"); val != "" {
		endpoint.startDelimiter = val
	}
	if val := query.Get("endDelimiter"); val != "" {
		endpoint.endDelimiter = val
	}

	return endpoint, nil
}

func isUTF8Encoding(encoding string) bool {
	return strings.EqualFold(encoding, "UTF-8") || strings.EqualFold(encoding, "UTF8")
}

// parseBool parses a string as a boolean.
func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("invalid boolean value: %s", s)
}

// TemplateEndpoint represents a template endpoint
type TemplateEndpoint struct {
	uri                     string
	path                    string
	component               *TemplateComponent
	contentCache            bool
	allowTemplateFromHeader bool
	encoding                string
	startDelimiter          string
	endDelimiter            string
}

// URI returns the endpoint URI.
func (e *TemplateEndpoint) URI() string {
	return e.uri
}

// CreateProducer creates a template producer.
func (e *TemplateEndpoint) CreateProducer() (Producer, error) {
	return &TemplateProducer{
		endpoint: e,
	}, nil
}

// CreateConsumer returns an error: the template component does not support consumers.
func (e *TemplateEndpoint) CreateConsumer(processor Processor) (Consumer, error) {
	return nil, fmt.Errorf("the template component does not support consumers")
}

// TemplateProducer represents a template producer.
type TemplateProducer struct {
	endpoint *TemplateEndpoint
}

// Start starts the template producer.
func (p *TemplateProducer) Start(ctx context.Context) error {
	// If contentCache is enabled, precompile the endpoint template into the
	// thread-safe component cache.
	if p.endpoint.contentCache {
		if err := ValidatePath(p.endpoint.path); err != nil {
			return fmt.Errorf("invalid template path: %w", err)
		}
		content, err := os.ReadFile(p.endpoint.path) // #nosec G304 -- validated by ValidatePath
		if err != nil {
			return fmt.Errorf("error reading template %s: %w", p.endpoint.path, err)
		}
		tmpl, err := p.parseTemplate(string(content), p.endpoint.path)
		if err != nil {
			return err
		}
		if p.endpoint.component != nil {
			p.endpoint.component.cacheTemplate(p.cacheKey(p.endpoint.path), tmpl)
		}
	}
	return nil
}

// Stop stops the template producer.
func (p *TemplateProducer) Stop() error {
	return nil
}

// Send performs the template transformation.
func (p *TemplateProducer) Send(exchange *Exchange) error {
	// Determine which template path to use.
	templatePath := p.endpoint.path
	if p.endpoint.allowTemplateFromHeader {
		if v, ok := exchange.GetHeader(CamelTemplatePath); ok && v != "" {
			if s, isString := v.(string); isString && s != "" {
				resolved, err := confineTemplatePath(s, p.endpoint.path)
				if err != nil {
					return err
				}
				templatePath = resolved
			}
		}
	}

	if err := ValidatePath(templatePath); err != nil {
		return fmt.Errorf("invalid template path: %w", err)
	}

	// Prepare the template data.
	data := prepareTemplateData(exchange)

	// Check the compiled template cache BEFORE reading from disk so repeated
	// Sends with contentCache=true (including header-selected templates)
	// never incur redundant os.ReadFile calls.
	if p.endpoint.contentCache && p.endpoint.component != nil {
		if tmpl := p.endpoint.component.getCachedTemplate(p.cacheKey(templatePath)); tmpl != nil {
			result, err := executeParsedTemplate(tmpl, data)
			if err != nil {
				return err
			}
			exchange.GetIn().SetBody(result)
			return nil
		}
	}

	// Cache miss or caching disabled: load from file (gosec G304).
	content, err := os.ReadFile(templatePath) // #nosec G304
	if err != nil {
		return fmt.Errorf("error reading template %s: %w", templatePath, err)
	}

	// Parse, optionally cache, and execute the template.
	result, err := p.executeTemplate(string(content), data, templatePath)
	if err != nil {
		return fmt.Errorf("error executing template: %w", err)
	}

	// Set the result as the message body.
	exchange.GetIn().SetBody(result)
	return nil
}

// executeTemplate parses and executes a template.
func (p *TemplateProducer) executeTemplate(content string, data any, name string) (string, error) {
	// Check the cache if contentCache is enabled.
	if p.endpoint.contentCache && p.endpoint.component != nil {
		if tmpl := p.endpoint.component.getCachedTemplate(p.cacheKey(name)); tmpl != nil {
			return executeParsedTemplate(tmpl, data)
		}
	}

	tmpl, err := p.parseTemplate(content, name)
	if err != nil {
		return "", err
	}

	// Cache the template if enabled.
	if p.endpoint.contentCache && p.endpoint.component != nil {
		p.endpoint.component.cacheTemplate(p.cacheKey(name), tmpl)
	}

	return executeParsedTemplate(tmpl, data)
}

func (p *TemplateProducer) parseTemplate(content, name string) (*template.Template, error) {
	// Use the base filename as the template name.
	templateName := filepath.Base(name)
	if templateName == "" {
		templateName = "template"
	}

	var tmpl *template.Template
	var err error

	// If custom delimiters are specified, use them.
	if p.endpoint.startDelimiter != "" || p.endpoint.endDelimiter != "" {
		startDelim := p.endpoint.startDelimiter
		if startDelim == "" {
			startDelim = "{{"
		}
		endDelim := p.endpoint.endDelimiter
		if endDelim == "" {
			endDelim = "}}"
		}
		tmpl = template.New(templateName).Delims(startDelim, endDelim).Funcs(templateFuncs())
		tmpl, err = tmpl.Parse(content)
	} else {
		tmpl, err = template.New(templateName).Funcs(templateFuncs()).Parse(content)
	}

	if err != nil {
		return nil, fmt.Errorf("error parsing template: %w", err)
	}
	return tmpl, nil
}

func executeParsedTemplate(tmpl *template.Template, data any) (string, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("error executing template: %w", err)
	}
	return buf.String(), nil
}

// cacheKey identifies a compiled template in the component-wide cache. The
// delimiters and canonicalized path form the key: two endpoints reading the
// same file with different delimiters compile different templates, while
// non-canonical path aliases share a single entry.
func (p *TemplateProducer) cacheKey(name string) string {
	clean := filepath.Clean(name)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	return p.endpoint.startDelimiter + "\x00" + p.endpoint.endDelimiter + "\x00" + clean
}

// getCachedTemplate retrieves a template from the cache.
func (c *TemplateComponent) getCachedTemplate(name string) *template.Template {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cache[name]
}

// cacheTemplate stores a template in the cache. When the cache already holds
// maxTemplateCacheEntries entries, a new key is not stored: the caller still
// executes the freshly parsed template, it is just recompiled on the next use.
// Existing keys are always updated in place.
func (c *TemplateComponent) cacheTemplate(name string, tmpl *template.Template) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.cache[name]; !exists && len(c.cache) >= maxTemplateCacheEntries {
		return
	}
	c.cache[name] = tmpl
}

// prepareTemplateData prepares the data available to the template.
func prepareTemplateData(exchange *Exchange) *TemplateData {
	data := &TemplateData{}

	// Exchange information.
	data.Exchange.ID = exchange.ID
	data.Exchange.Created = exchange.Created
	data.Exchange.Properties = make(map[string]any)
	for k, v := range exchange.Properties {
		data.Exchange.Properties[k] = v
	}

	// Message body — convert []byte to string if necessary.
	body := exchange.GetIn().GetBody()
	switch v := body.(type) {
	case []byte:
		data.In.Body = string(v)
	default:
		data.In.Body = v
	}
	data.Body = data.In.Body // Alias

	// Headers
	data.In.Headers = make(map[string]any)
	for k, v := range exchange.GetIn().Headers {
		// Convert []byte to string for headers as well.
		switch val := v.(type) {
		case []byte:
			data.In.Headers[k] = string(val)
		default:
			data.In.Headers[k] = val
		}
	}
	data.Headers = data.In.Headers // Alias

	return data
}

// templateFuncs returns the functions available in templates.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		// Utility functions.
		"upper": strings.ToUpper,
		"lower": strings.ToLower,
		//lint:ignore SA1019 strings.Title has no dependency-free Unicode equivalent in the zero-dep core
		"title":     strings.Title,
		"trim":      strings.TrimSpace,
		"join":      strings.Join,
		"split":     strings.Split,
		"contains":  strings.Contains,
		"hasPrefix": strings.HasPrefix,
		"hasSuffix": strings.HasSuffix,
		"replace": func(old, new, s string) string {
			return strings.ReplaceAll(s, old, new)
		},
		"replaceN": strings.Replace,
		// json encodes a value as JSON for JSON payload templates. The value
		// is marshalled by encoding/json, which escapes '<', '>', '&', U+2028
		// and U+2029 as \uXXXX: the output can neither open an HTML tag nor
		// end a <script> block, so returning template.HTML (to keep the JSON
		// quotes intact in text context) is safe for any value. Inside a
		// <script> block use {{.Body}} instead: html/template already
		// JSON-encodes values in JavaScript context (gosec G203).
		"json": templateJSON,
		// Function for marking content as safe (no HTML escaping). Deliberate
		// escape hatch for already-trusted content (gosec G203).
		"safeHTML": func(v any) template.HTML {
			switch val := v.(type) {
			case string:
				return template.HTML(val) // #nosec G203
			case template.HTML:
				return val
			default:
				return template.HTML(fmt.Sprintf("%v", val)) // #nosec G203
			}
		},
		// Date functions.
		"now": time.Now,
		"formatDate": func(layout string, t time.Time) string {
			return t.Format(layout)
		},
		"formatTime": func(layout string, t time.Time) string {
			return t.Format(layout)
		},
		// Type conversion functions.
		"toString": toString,
		"toInt": func(v any) int {
			switch val := v.(type) {
			case int:
				return val
			case int64:
				return int(val)
			case float64:
				return int(val)
			case json.Number:
				i, _ := valueAsInt(val)
				return i
			case string:
				var i int
				fmt.Sscanf(val, "%d", &i)
				return i
			}
			return 0
		},
		"toFloat": func(v any) float64 {
			switch val := v.(type) {
			case float64:
				return val
			case json.Number:
				return toFloat64(val)
			case int:
				return float64(val)
			case int64:
				return float64(val)
			case string:
				var f float64
				fmt.Sscanf(val, "%f", &f)
				return f
			}
			return 0
		},
	}
}

// templateJSON implements the "json" template function (see templateFuncs).
func templateJSON(v any) (template.HTML, error) {
	if b, ok := v.([]byte); ok {
		v = string(b) // a []byte body is text, not base64 data
	}
	out, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("json: %w", err)
	}
	return template.HTML(out), nil // #nosec G203 -- HTML-safe JSON, see templateFuncs
}

// toString converts any value to a string.
func toString(v any) string {
	return FormatValue(v)
}

// confineTemplatePath resolves a CamelTemplatePath header against the
// directory of the endpoint template. Absolute paths are accepted only when
// they stay inside that directory (ValidatePathInDir), so the opt-in header
// override cannot read arbitrary files.
func confineTemplatePath(name, endpointPath string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("template: CamelTemplatePath cannot be empty")
	}
	baseDir := filepath.Dir(endpointPath)
	if baseDir == "" {
		baseDir = "."
	}
	target := name
	if isPureRelativePath(name) {
		target = joinRawPath(baseDir, name)
	}
	if err := ValidatePathInDir(target, baseDir); err != nil {
		return "", fmt.Errorf("template: %w", err)
	}
	return filepath.Clean(target), nil
}
