package yamldsl

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/tranchida/gocamel"
	"go.yaml.in/yaml/v3"
)

// PropertyResolver resolves {{prop:<key>}} placeholders referenced in YAML
// routes. Return (value, true, nil) when found, ("", false, nil) when absent,
// or a non-nil error if lookup failed.
type PropertyResolver interface {
	ResolveProperty(key string) (value string, ok bool, err error)
}

// SecretResolver resolves {{secret:<key>}} placeholders referenced in YAML
// routes. Resolved values are treated as sensitive and are scrubbed from loader
// errors and never stored in exported Graph structures.
type SecretResolver interface {
	ResolveSecret(key string) (value string, ok bool, err error)
}

// PropertyResolverFunc adapts a function to PropertyResolver.
type PropertyResolverFunc func(key string) (string, bool, error)

// ResolveProperty implements PropertyResolver.
func (f PropertyResolverFunc) ResolveProperty(key string) (string, bool, error) {
	return f(key)
}

// SecretResolverFunc adapts a function to SecretResolver.
type SecretResolverFunc func(key string) (string, bool, error)

// ResolveSecret implements SecretResolver.
func (f SecretResolverFunc) ResolveSecret(key string) (string, bool, error) {
	return f(key)
}

// MapPropertyResolver resolves {{prop:<key>}} placeholders from a static map.
type MapPropertyResolver map[string]string

// ResolveProperty implements PropertyResolver.
func (m MapPropertyResolver) ResolveProperty(key string) (string, bool, error) {
	v, ok := m[key]
	return v, ok, nil
}

// MapSecretResolver resolves {{secret:<key>}} placeholders from a static map.
type MapSecretResolver map[string]string

// ResolveSecret implements SecretResolver.
func (m MapSecretResolver) ResolveSecret(key string) (string, bool, error) {
	v, ok := m[key]
	return v, ok, nil
}

// Option configures LoadRoutes*, ParseGraph*, and ParseAndValidate.
type Option func(*loadOptions)

type loadOptions struct {
	propResolver        PropertyResolver
	secretResolver      SecretResolver
	validationCtx       *gocamel.CamelContext
	allowedSchemes      map[string]bool
	requirePlaceholders bool
}

// WithPropertyResolver configures the resolver used for {{prop:<key>}}
// placeholders.
func WithPropertyResolver(r PropertyResolver) Option {
	return func(o *loadOptions) {
		o.propResolver = r
	}
}

// WithSecretResolver configures the resolver used for {{secret:<key>}}
// placeholders. Resolved values are never emitted into exported graphs or
// returned error messages.
func WithSecretResolver(r SecretResolver) Option {
	return func(o *loadOptions) {
		o.secretResolver = r
	}
}

// WithValidationContext supplies a CamelContext used during dry-run validation
// (ParseGraph / ParseAndValidate) to check that referenced endpoint schemes and
// registry beans exist without adding or modifying any routes in ctx.
func WithValidationContext(ctx *gocamel.CamelContext) Option {
	return func(o *loadOptions) {
		o.validationCtx = ctx
	}
}

// WithAllowedSchemes restricts endpoint URI schemes accepted during loading or
// dry-run validation (case-insensitive, e.g. "nats-js", "http", "direct").
func WithAllowedSchemes(schemes ...string) Option {
	return func(o *loadOptions) {
		if o.allowedSchemes == nil {
			o.allowedSchemes = make(map[string]bool, len(schemes))
		}
		for _, s := range schemes {
			if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
				o.allowedSchemes[s] = true
			}
		}
	}
}

// WithRequirePlaceholders forces dry-run validation (ParseGraph /
// ParseAndValidate) to fail if any {{prop:...}} (without default) or
// {{secret:...}} placeholder cannot be resolved by the configured resolvers.
func WithRequirePlaceholders(strict bool) Option {
	return func(o *loadOptions) {
		o.requirePlaceholders = strict
	}
}

func applyOptions(opts []Option) loadOptions {
	var cfg loadOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

type placeholderKind int

const (
	placeholderLiteral placeholderKind = iota
	placeholderProp
	placeholderSecret
)

type placeholderToken struct {
	kind       placeholderKind
	raw        string // verbatim source substring
	key        string
	defaultVal string
	hasDefault bool
}

// parsePlaceholders splits input into literal segments and typed
// {{prop:<key>[:<default>]}} / {{secret:<key>}} placeholders. Non-matching
// {{...}} constructs (such as Go template actions {{.Name}}) are preserved
// verbatim as literal text.
func parsePlaceholders(input string) ([]placeholderToken, error) {
	if !strings.Contains(input, "{{") {
		return []placeholderToken{{kind: placeholderLiteral, raw: input}}, nil
	}

	var tokens []placeholderToken
	pos := 0
	for pos < len(input) {
		idx := strings.Index(input[pos:], "{{")
		if idx < 0 {
			tokens = append(tokens, placeholderToken{kind: placeholderLiteral, raw: input[pos:]})
			break
		}
		start := pos + idx
		if start > pos {
			tokens = append(tokens, placeholderToken{kind: placeholderLiteral, raw: input[pos:start]})
		}

		rest := input[start+2:]
		isProp := strings.HasPrefix(rest, "prop:")
		isSecret := strings.HasPrefix(rest, "secret:")
		endRel := strings.Index(rest, "}}")
		if endRel < 0 {
			if isProp || isSecret {
				return nil, fmt.Errorf("unclosed placeholder starting at %q", truncateSnippet(input[start:], 32))
			}
			tokens = append(tokens, placeholderToken{kind: placeholderLiteral, raw: input[start:]})
			break
		}

		raw := input[start : start+2+endRel+2]
		body := rest[:endRel]
		pos = start + 2 + endRel + 2

		switch {
		case isProp:
			spec := body[len("prop:"):]
			key, defVal, hasDefault := strings.Cut(spec, ":")
			if !isValidPlaceholderKey(key) {
				return nil, fmt.Errorf("invalid property placeholder %q: key must match [A-Za-z0-9._/-]+", raw)
			}
			tokens = append(tokens, placeholderToken{
				kind:       placeholderProp,
				raw:        raw,
				key:        key,
				defaultVal: defVal,
				hasDefault: hasDefault,
			})
		case isSecret:
			spec := body[len("secret:"):]
			if strings.Contains(spec, ":") {
				return nil, fmt.Errorf("secret placeholder %q must not specify an inline default value", raw)
			}
			if !isValidPlaceholderKey(spec) {
				return nil, fmt.Errorf("invalid secret placeholder %q: key must match [A-Za-z0-9._/-]+", raw)
			}
			tokens = append(tokens, placeholderToken{
				kind: placeholderSecret,
				raw:  raw,
				key:  spec,
			})
		default:
			// Preserve Go template actions such as {{.Name}} verbatim.
			tokens = append(tokens, placeholderToken{kind: placeholderLiteral, raw: raw})
		}
	}
	return tokens, nil
}

func isValidPlaceholderKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		isPunct := c == '.' || c == '_' || c == '-' || c == '/'
		if !isAlpha && !isDigit && !isPunct {
			return false
		}
	}
	return true
}

func truncateSnippet(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func tokensHaveSecret(tokens []placeholderToken) bool {
	for _, t := range tokens {
		if t.kind == placeholderSecret {
			return true
		}
	}
	return false
}

func tokensHavePlaceholder(tokens []placeholderToken) bool {
	for _, t := range tokens {
		if t.kind != placeholderLiteral {
			return true
		}
	}
	return false
}

// uriPlaceholderEscaper escapes placeholder values according to their position
// in an endpoint URI template (mirroring gocamel.InterpolateURI) so a property
// or secret value cannot break out of a query parameter or authority segment.
type uriPlaceholderEscaper struct {
	sawScheme   bool
	inAuthority bool
	inQuery     bool
}

var (
	placeholderPathEscaper      = strings.NewReplacer("?", "%3F", "#", "%23")
	placeholderAuthorityEscaper = strings.NewReplacer("/", "%2F", "@", "%40", "?", "%3F", "#", "%23", `\`, "%5C", ",", "%2C")
)

func (e *uriPlaceholderEscaper) observeLiteral(literal string) {
	if e.inQuery {
		return
	}
	rest := literal
	if !e.sawScheme {
		if idx := strings.Index(literal, "://"); idx >= 0 {
			if !strings.ContainsAny(literal[:idx], "/?#") {
				e.sawScheme = true
				e.inAuthority = true
				rest = literal[idx+3:]
			}
		}
	}
	if !e.sawScheme && strings.Contains(rest, ":") {
		e.sawScheme = true
	}
	if strings.ContainsAny(rest, "/?#") {
		e.sawScheme = true
		e.inAuthority = false
	}
	if strings.ContainsAny(rest, "?#") {
		e.inQuery = true
	}
}

func (e *uriPlaceholderEscaper) escape(value string) string {
	switch {
	case e.inQuery:
		return url.QueryEscape(value)
	case !e.sawScheme:
		return value
	case e.inAuthority:
		return placeholderAuthorityEscaper.Replace(value)
	default:
		return placeholderPathEscaper.Replace(value)
	}
}

// resolveScalarText resolves {{prop:...}} and {{secret:...}} placeholders in a
// plain scalar string. In dryRun mode, resolved secrets are never written into
// the returned string (hasUnresolved is set to true instead).
func (l *loader) resolveScalarText(n *yaml.Node, raw string, allowSecret bool) (resolved string, hasUnresolved bool, err error) {
	tokens, parseErr := parsePlaceholders(raw)
	if parseErr != nil {
		return "", false, nodeError(n, "%s", parseErr.Error())
	}
	if !tokensHavePlaceholder(tokens) {
		return raw, false, nil
	}

	var sb strings.Builder
	for _, tok := range tokens {
		switch tok.kind {
		case placeholderLiteral:
			sb.WriteString(tok.raw)
		case placeholderProp:
			l.recordProperty(tok.key)
			val, resolvedOK, err := l.lookupProp(n, tok)
			if err != nil {
				return "", false, err
			}
			if !resolvedOK {
				hasUnresolved = true
				sb.WriteString(tok.raw)
			} else {
				sb.WriteString(val)
			}
		case placeholderSecret:
			l.recordSecret(tok.key)
			if !allowSecret {
				return "", false, nodeError(n, "secret placeholder %q is not allowed in this step", tok.key)
			}
			val, resolvedOK, err := l.lookupSecret(n, tok)
			if err != nil {
				return "", false, err
			}
			if l.dryRun || !resolvedOK {
				hasUnresolved = true
				sb.WriteString(tok.raw)
			} else {
				sb.WriteString(val)
			}
		}
	}
	return sb.String(), hasUnresolved, nil
}

// resolveURIText resolves placeholders in an endpoint URI with URI-context
// escaping, returning both the resolved URI (for runtime wiring) and a safe
// symbolic/redacted URI (for graphs and error messages).
func (l *loader) resolveURIText(n *yaml.Node, raw string) (resolved, display string, hasUnresolved bool, err error) {
	tokens, parseErr := parsePlaceholders(raw)
	if parseErr != nil {
		return "", "", false, nodeError(n, "%s", parseErr.Error())
	}
	display = redactSymbolicURI(raw)
	if !tokensHavePlaceholder(tokens) {
		return raw, display, false, nil
	}

	var sb strings.Builder
	escaper := uriPlaceholderEscaper{}
	for _, tok := range tokens {
		switch tok.kind {
		case placeholderLiteral:
			sb.WriteString(tok.raw)
			escaper.observeLiteral(tok.raw)
		case placeholderProp:
			l.recordProperty(tok.key)
			val, resolvedOK, err := l.lookupProp(n, tok)
			if err != nil {
				return "", "", false, err
			}
			if !resolvedOK {
				hasUnresolved = true
				sb.WriteString(tok.raw)
			} else {
				sb.WriteString(escaper.escape(val))
			}
		case placeholderSecret:
			l.recordSecret(tok.key)
			val, resolvedOK, err := l.lookupSecret(n, tok)
			if err != nil {
				return "", "", false, err
			}
			if l.dryRun || !resolvedOK {
				hasUnresolved = true
				sb.WriteString(tok.raw)
			} else {
				sb.WriteString(escaper.escape(val))
			}
		}
	}
	return sb.String(), display, hasUnresolved, nil
}

func (l *loader) lookupProp(n *yaml.Node, tok placeholderToken) (string, bool, error) {
	if l.opts.propResolver != nil {
		val, ok, err := l.opts.propResolver.ResolveProperty(tok.key)
		if err != nil {
			return "", false, nodeError(n, "failed to resolve property %q: %v", tok.key, err)
		}
		if ok {
			return val, true, nil
		}
	}
	if tok.hasDefault {
		return tok.defaultVal, true, nil
	}
	if !l.dryRun || l.opts.requirePlaceholders {
		if l.opts.propResolver == nil {
			return "", false, nodeError(n, "unresolved property placeholder %q (no PropertyResolver configured)", tok.key)
		}
		return "", false, nodeError(n, "unresolved property placeholder %q", tok.key)
	}
	return "", false, nil
}

func (l *loader) lookupSecret(n *yaml.Node, tok placeholderToken) (string, bool, error) {
	if l.opts.secretResolver != nil {
		val, ok, err := l.opts.secretResolver.ResolveSecret(tok.key)
		if err != nil {
			return "", false, nodeError(n, "failed to resolve secret %q: %v", tok.key, err)
		}
		if ok {
			l.trackSecret(val)
			return val, true, nil
		}
	}
	if !l.dryRun || l.opts.requirePlaceholders {
		if l.opts.secretResolver == nil {
			return "", false, nodeError(n, "unresolved secret placeholder %q (no SecretResolver configured)", tok.key)
		}
		return "", false, nodeError(n, "unresolved secret placeholder %q", tok.key)
	}
	return "", false, nil
}

// buildSecretSafeSimple compiles a Simple template that contains {{secret:...}}
// placeholders without ever passing resolved secret values through
// gocamel.ParseSimpleTemplate. Each non-secret segment is parsed and evaluated
// independently, and secret values are concatenated verbatim at runtime.
func (l *loader) buildSecretSafeSimple(n *yaml.Node, raw, what string) (func(*gocamel.Exchange) (any, error), error) {
	tokens, parseErr := parsePlaceholders(raw)
	if parseErr != nil {
		return nil, nodeError(n, "%s: %s", what, parseErr.Error())
	}

	type segment struct {
		isSecret bool
		secret   string
		tmpl     *gocamel.SimpleTemplate
	}

	var segments []segment
	var chunk strings.Builder

	flushChunk := func() error {
		if chunk.Len() == 0 {
			return nil
		}
		text := chunk.String()
		chunk.Reset()
		tmpl, err := gocamel.ParseSimpleTemplate(text)
		if err != nil {
			return nodeError(n, "%s: invalid simple expression %q: %v", what, text, err)
		}
		segments = append(segments, segment{tmpl: tmpl})
		return nil
	}

	for _, tok := range tokens {
		switch tok.kind {
		case placeholderLiteral:
			chunk.WriteString(tok.raw)
		case placeholderProp:
			l.recordProperty(tok.key)
			val, resolvedOK, err := l.lookupProp(n, tok)
			if err != nil {
				return nil, err
			}
			if !resolvedOK {
				chunk.WriteString("placeholder")
			} else {
				chunk.WriteString(val)
			}
		case placeholderSecret:
			l.recordSecret(tok.key)
			if err := flushChunk(); err != nil {
				return nil, err
			}
			val, _, err := l.lookupSecret(n, tok)
			if err != nil {
				return nil, err
			}
			if !l.dryRun {
				segments = append(segments, segment{isSecret: true, secret: val})
			}
		}
	}
	if err := flushChunk(); err != nil {
		return nil, err
	}
	if l.dryRun {
		return nil, nil
	}

	return func(ex *gocamel.Exchange) (any, error) {
		var sb strings.Builder
		for _, seg := range segments {
			if seg.isSecret {
				sb.WriteString(seg.secret)
				continue
			}
			val, err := seg.tmpl.EvaluateAsString(ex)
			if err != nil {
				return nil, err
			}
			sb.WriteString(val)
		}
		return sb.String(), nil
	}, nil
}

func (l *loader) trackSecret(val string) {
	if val == "" {
		return
	}
	if l.secretSet == nil {
		l.secretSet = make(map[string]struct{})
	}
	if _, seen := l.secretSet[val]; !seen {
		l.secretSet[val] = struct{}{}
		l.resolvedSecrets = append(l.resolvedSecrets, val)
	}
}

func (l *loader) scrubError(err error) error {
	if err == nil || len(l.resolvedSecrets) == 0 {
		return err
	}
	var pe *ParseError
	if errors.As(err, &pe) {
		return &ParseError{
			Line:    pe.Line,
			Column:  pe.Column,
			Message: scrubString(pe.Message, l.resolvedSecrets),
			Err:     l.scrubError(pe.Err),
		}
	}
	return errors.New(scrubString(err.Error(), l.resolvedSecrets))
}

func scrubString(s string, secrets []string) string {
	if len(secrets) == 0 || s == "" {
		return s
	}
	ordered := make([]string, len(secrets))
	copy(ordered, secrets)
	sort.Slice(ordered, func(i, j int) bool {
		return len(ordered[i]) > len(ordered[j])
	})
	for _, sec := range ordered {
		if sec == "" {
			continue
		}
		s = strings.ReplaceAll(s, sec, "xxxxx")
		if qe := url.QueryEscape(sec); qe != sec {
			s = strings.ReplaceAll(s, qe, "xxxxx")
		}
		if pe := url.PathEscape(sec); pe != sec {
			s = strings.ReplaceAll(s, pe, "xxxxx")
		}
	}
	return s
}

// sensitiveParamKeys mirrors gocamel's canonical sensitive URI query keys so
// hardcoded literal credentials in YAML URIs or parameters are masked in
// exported Graphs while symbolic {{secret:...}} / {{prop:...}} references
// remain readable.
var sensitiveParamKeys = map[string]bool{
	"password":           true,
	"pass":               true,
	"passwd":             true,
	"secret":             true,
	"token":              true,
	"passcode":           true,
	"apikey":             true,
	"api_key":            true,
	"apitoken":           true,
	"authorizationtoken": true,
	"accesstoken":        true,
	"access_token":       true,
	"accesskey":          true,
	"access_key":         true,
	"clientsecret":       true,
	"client_secret":      true,
	"privatekey":         true,
	"private_key":        true,
}

func isPlaceholderValue(v string) bool {
	return strings.Contains(v, "{{prop:") || strings.Contains(v, "{{secret:")
}

func redactParameterDisplay(key, rawValue string) string {
	if isPlaceholderValue(rawValue) {
		return rawValue
	}
	if sensitiveParamKeys[strings.ToLower(key)] && rawValue != "" {
		return "xxxxx"
	}
	if strings.EqualFold(key, "servers") {
		return redactServersDisplay(rawValue)
	}
	return rawValue
}

func redactServersDisplay(servers string) string {
	parts := strings.Split(servers, ",")
	for i, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || isPlaceholderValue(trimmed) {
			continue
		}
		parts[i] = gocamel.RedactURI(trimmed)
	}
	return strings.Join(parts, ",")
}

// redactSymbolicURI masks hardcoded credentials in rawURI while keeping
// symbolic {{prop:...}} and {{secret:...}} placeholders intact for UI display.
func redactSymbolicURI(rawURI string) string {
	rest, fragment, hasFragment := strings.Cut(rawURI, "#")
	base, query, hasQuery := strings.Cut(rest, "?")

	if !isPlaceholderValue(base) {
		base = gocamel.RedactURI(base)
	} else if idx := strings.Index(base, "://"); idx >= 0 {
		// Still redact a raw user:pass@ before host if password itself is not a placeholder.
		after := base[idx+3:]
		delim := strings.IndexAny(after, "/?#")
		auth := after
		if delim >= 0 {
			auth = after[:delim]
		}
		if at := strings.LastIndexByte(auth, '@'); at >= 0 {
			userInfo := auth[:at]
			if colon := strings.IndexByte(userInfo, ':'); colon >= 0 {
				pass := userInfo[colon+1:]
				if !isPlaceholderValue(pass) && pass != "" {
					base = base[:idx+3] + userInfo[:colon+1] + "xxxxx" + after[at:]
				}
			}
		}
	}

	if hasQuery {
		pairs := strings.Split(query, "&")
		for i, pair := range pairs {
			name, val, hasEq := strings.Cut(pair, "=")
			if !hasEq {
				continue
			}
			if isPlaceholderValue(val) {
				continue
			}
			decodedName := name
			if un, err := url.QueryUnescape(name); err == nil {
				decodedName = un
			}
			if sensitiveParamKeys[strings.ToLower(decodedName)] && val != "" {
				pairs[i] = name + "=xxxxx"
			} else if strings.EqualFold(decodedName, "servers") {
				decodedVal := val
				if un, err := url.QueryUnescape(val); err == nil {
					decodedVal = un
				}
				redacted := redactServersDisplay(decodedVal)
				if redacted != decodedVal {
					pairs[i] = name + "=" + redacted
				}
			}
		}
		base += "?" + strings.Join(pairs, "&")
	}
	if hasFragment {
		base += "#" + fragment
	}
	return base
}

// extractScheme returns the lowercase URI scheme when raw starts with a literal
// scheme before any placeholder, or "" if the scheme itself is dynamic.
func extractScheme(raw string) string {
	idx := strings.IndexByte(raw, ':')
	if idx <= 0 {
		return ""
	}
	candidate := raw[:idx]
	if strings.ContainsAny(candidate, "/?#{}$ ") {
		return ""
	}
	return strings.ToLower(candidate)
}
