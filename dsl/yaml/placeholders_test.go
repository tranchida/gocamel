package yamldsl

import (
	"errors"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tranchida/gocamel"
)

func TestPlaceholders_PropertiesDefaultsAndGoTemplates(t *testing.T) {
	ctx := newContext(t)
	props := MapPropertyResolver{
		"orders.target": "mock:orders-out",
		"orders.env":    "prod",
		"retry.max":     "2",
	}

	routes, err := LoadRoutesFromBytes(ctx, []byte(`
- route:
    id: "{{prop:route.id:orders-default}}"
    messageHistory: "{{prop:route.history:true}}"
    errorHandler:
      deadLetterChannel:
        deadLetterUri: "mock:{{prop:dlq.name:dlq-default}}"
        redeliveryPolicy:
          maximumRedeliveries: "{{prop:retry.max}}"
          redeliveryDelay: "{{prop:retry.delay:10ms}}"
    from:
      uri: "direct:{{prop:orders.in:ingest}}"
      steps:
        - setHeader:
            name: X-Env
            constant: "{{prop:orders.env}}"
        - setHeader:
            name: X-Default-URL
            constant: "{{prop:nats.url:nats://127.0.0.1:4222}}"
        - setBody:
            constant: "Hello {{.CustomerName}} from {{prop:orders.env}}"
        - to: "{{prop:orders.target}}"
`), WithPropertyResolver(props))
	require.NoError(t, err)
	require.Len(t, routes, 1)
	assert.Equal(t, "orders-default", routes[0].ID)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	_, err = send(t, ctx, "direct:ingest", "ignored", nil)
	require.NoError(t, err)

	out := mock(t, ctx, "orders-out")
	require.Equal(t, 1, out.MessageCount())
	// Go template action {{.CustomerName}} must remain untouched!
	assert.Equal(t, "Hello {{.CustomerName}} from prod", out.Body(0))
	env, _ := out.Header(0, "X-Env")
	assert.Equal(t, "prod", env)
	defURL, _ := out.Header(0, "X-Default-URL")
	assert.Equal(t, "nats://127.0.0.1:4222", defURL)
}

func TestPlaceholders_SecretsAndSimpleInjectionDefense(t *testing.T) {
	ctx := newContext(t)

	// Secret intentionally contains Simple syntax (${body}) and URI delimiters (&allowHeaderOverride=true).
	trickySecret := "tok_${body}_&allowHeaderOverride=true"

	type combinedStore struct {
		props   map[string]string
		secrets map[string]string
	}
	store := &combinedStore{
		props:   map[string]string{"dest": "out"},
		secrets: map[string]string{"erp.token": trickySecret},
	}

	routes, err := LoadRoutesFromBytes(ctx, []byte(`
- from:
    uri: direct:sec
    steps:
      - setHeader:
          name: X-Const-Auth
          constant: "Bearer {{secret:erp.token}}"
      - setHeader:
          name: X-Simple-Auth
          simple: "${header.prefix}:{{secret:erp.token}}"
      - to:
          uri: "mock:{{prop:dest}}"
          parameters:
            token: "{{secret:erp.token}}"
`),
		WithPropertyResolver(PropertyResolverFunc(func(k string) (string, bool, error) {
			v, ok := store.props[k]
			return v, ok, nil
		})),
		WithSecretResolver(SecretResolverFunc(func(k string) (string, bool, error) {
			v, ok := store.secrets[k]
			return v, ok, nil
		})),
	)
	require.NoError(t, err)
	require.Len(t, routes, 1)

	require.NoError(t, ctx.Start())
	t.Cleanup(func() { _ = ctx.Stop() })

	_, err = send(t, ctx, "direct:sec", "SENSITIVE_BODY", map[string]any{"prefix": "ApiKey"})
	require.NoError(t, err)

	out := mock(t, ctx, "out")
	require.Equal(t, 1, out.MessageCount())

	constAuth, _ := out.Header(0, "X-Const-Auth")
	assert.Equal(t, "Bearer "+trickySecret, constAuth)

	// ${body} inside the secret MUST NOT have been evaluated into "SENSITIVE_BODY"!
	simpleAuth, _ := out.Header(0, "X-Simple-Auth")
	assert.Equal(t, "ApiKey:"+trickySecret, simpleAuth)
	assert.NotContains(t, simpleAuth, "SENSITIVE_BODY")
}

type captureURIComponent struct {
	lastURI string
}

func (c *captureURIComponent) CreateEndpoint(uri string) (gocamel.Endpoint, error) {
	c.lastURI = uri
	return nil, errors.New("boom: bad endpoint " + uri)
}

func TestPlaceholders_SecretNeverLeaksInErrorsAndEscapesURIContext(t *testing.T) {
	secretVal := "s3cr3t&allowHeaderOverride=true"

	t.Run("inline query placeholder escapes ampersand and scrubs secret from errors", func(t *testing.T) {
		ctx := newContext(t)
		capComp := &captureURIComponent{}
		ctx.AddComponent("capture", capComp)

		_, err := LoadRoutesFromBytes(ctx, []byte(`
- from:
    uri: "capture:orders?token={{secret:api.token}}&safe=1"
    steps: []
`), WithSecretResolver(MapSecretResolver{"api.token": secretVal}))
		require.Error(t, err)

		// Returned error must NEVER expose raw or URL-encoded secret!
		assert.NotContains(t, err.Error(), secretVal)
		assert.NotContains(t, err.Error(), url.QueryEscape(secretVal))
		assert.NotContains(t, err.Error(), "s3cr3t")

		// Captured URI must have query-escaped the secret so allowHeaderOverride was NOT injected as a separate param!
		parsed, parseErr := url.Parse(capComp.lastURI)
		require.NoError(t, parseErr)
		assert.Equal(t, secretVal, parsed.Query().Get("token"))
		assert.Empty(t, parsed.Query().Get("allowHeaderOverride"))
		assert.Equal(t, "1", parsed.Query().Get("safe"))
	})

	t.Run("simple syntax error next to secret never leaks secret", func(t *testing.T) {
		ctx := newContext(t)
		_, err := LoadRoutesFromBytes(ctx, []byte(`
- from:
    uri: direct:a
    steps:
      - setHeader:
          name: X-Auth
          simple: "${unclosed {{secret:api.token}}"
`), WithSecretResolver(MapSecretResolver{"api.token": "ultra-secret-value"}))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "ultra-secret-value")
	})
}

func TestPlaceholders_ValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		opts []Option
		want string
	}{
		{
			name: "missing property resolver",
			yaml: "- from:\n    uri: \"direct:{{prop:in}}\"\n    steps: []",
			want: `unresolved property placeholder "in"`,
		},
		{
			name: "missing secret resolver",
			yaml: "- from:\n    uri: \"direct:a?token={{secret:tok}}\"\n    steps: []",
			want: `unresolved secret placeholder "tok"`,
		},
		{
			name: "resolver returns error",
			yaml: "- from:\n    uri: \"direct:{{prop:in}}\"\n    steps: []",
			opts: []Option{WithPropertyResolver(PropertyResolverFunc(func(string) (string, bool, error) {
				return "", false, errors.New("vault offline")
			}))},
			want: `failed to resolve property "in": vault offline`,
		},
		{
			name: "secret default disallowed",
			yaml: "- from:\n    uri: \"direct:a?token={{secret:tok:fallback}}\"\n    steps: []",
			opts: []Option{WithSecretResolver(MapSecretResolver{"tok": "x"})},
			want: "must not specify an inline default value",
		},
		{
			name: "empty property key",
			yaml: "- from:\n    uri: \"direct:{{prop:}}\"\n    steps: []",
			want: "invalid property placeholder",
		},
		{
			name: "unclosed placeholder",
			yaml: "- from:\n    uri: \"direct:{{prop:unclosed\"\n    steps: []",
			want: "unclosed placeholder",
		},
		{
			name: "secret disallowed in log step",
			yaml: "- from:\n    uri: direct:a\n    steps:\n      - log: \"token={{secret:tok}}\"",
			opts: []Option{WithSecretResolver(MapSecretResolver{"tok": "secret"})},
			want: "secret placeholder \"tok\" is not allowed",
		},
		{
			name: "secret disallowed in filter predicate",
			yaml: "- from:\n    uri: direct:a\n    steps:\n      - filter:\n          simple: \"${body} == '{{secret:tok}}'\"",
			opts: []Option{WithSecretResolver(MapSecretResolver{"tok": "secret"})},
			want: "secret placeholders are not allowed",
		},
		{
			name: "secret disallowed in choice when predicate",
			yaml: "- from:\n    uri: direct:a\n    steps:\n      - choice:\n          when:\n            - simple: \"${body} == '{{secret:tok}}'\"\n              steps:\n                - to: mock:out",
			opts: []Option{WithSecretResolver(MapSecretResolver{"tok": "secret"})},
			want: "secret placeholders are not allowed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newContext(t)
			_, err := LoadRoutesFromBytes(ctx, []byte(tc.yaml), tc.opts...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)

			var pe *ParseError
			require.True(t, errors.As(err, &pe), "error should unwrap to *ParseError")
			assert.Greater(t, pe.Line, 0)
		})
	}
}
