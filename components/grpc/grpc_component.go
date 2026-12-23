package grpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	gocamel "github.com/tranchida/gocamel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// grpcFullMethodPattern validates a full gRPC method path, accepting both
// "/Service/Method" and "Service/Method" notations (the service part may be
// package-qualified, e.g. "helloworld.Greeter").
var grpcFullMethodPattern = regexp.MustCompile(`^/?[A-Za-z_][\w.]*/[A-Za-z_]\w*$`)

// Well-known Camel gRPC headers
const (
	// CamelGrpcMethod overrides the method configured in the URI. Honoured ONLY
	// when the endpoint sets allowHeaderOverride=true — see GRPCProducer.Send.
	CamelGrpcMethod            = "CamelGrpcMethod"
	CamelGrpcService           = "CamelGrpcService"
	CamelGrpcStatusCode        = "CamelGrpcStatusCode"
	CamelGrpcStatusDescription = "CamelGrpcStatusDescription"
	CamelGrpcMetadata          = "CamelGrpcMetadata"
)

// sensitiveOutboundHeaders are exchange headers carrying credentials or
// session state. They are never forwarded as outgoing RPC metadata (matching
// is case-insensitive), so a producer sitting downstream of a consumer does
// not leak a client's credentials to the remote server.
var sensitiveOutboundHeaders = map[string]bool{
	"authorization":       true,
	"cookie":              true,
	"proxy-authorization": true,
	"set-cookie":          true,
	"www-authenticate":    true,
}

// transportHeaders describe the connection or the framing of the message they
// were received with, usually an HTTP request. gRPC manages its own: a server
// resets the stream of a call that carries them.
var transportHeaders = map[string]bool{
	"connection":        true,
	"content-length":    true,
	"host":              true,
	"http2-settings":    true,
	"keep-alive":        true,
	"proxy-connection":  true,
	"te":                true,
	"trailer":           true,
	"transfer-encoding": true,
	"upgrade":           true,
}

// validMetadata reports whether gRPC accepts the metadata pair. Values must be
// printable ASCII, except for the binary "-bin" keys.
func validMetadata(key string, values []string) bool {
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_' {
			return false
		}
	}
	if key == "" || strings.HasSuffix(key, "-bin") {
		return key != ""
	}
	return !slices.ContainsFunc(values, func(value string) bool {
		return strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 || r > 0x7E })
	})
}

// parseForwardHeaders builds the case-insensitive header allowlist from the
// forwardHeaders URI option. It returns nil when the option is unset or
// empty, meaning "forward all non-Camel, non-sensitive headers".
func parseForwardHeaders(value string) map[string]bool {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	allow := make(map[string]bool)
	for _, name := range strings.Split(value, ",") {
		if name = strings.TrimSpace(name); name != "" {
			allow[strings.ToLower(name)] = true
		}
	}
	if len(allow) == 0 {
		return nil
	}
	return allow
}

// RawBytesCodec encodes and decodes raw bytes or proto.Message values.
type RawBytesCodec struct{}

// Marshal encodes a message into bytes.
func (RawBytesCodec) Marshal(v any) ([]byte, error) {
	switch val := v.(type) {
	case []byte:
		return val, nil
	case *[]byte:
		if val != nil {
			return *val, nil
		}
		return []byte{}, nil
	case string:
		return []byte(val), nil
	case proto.Message:
		return proto.Marshal(val)
	default:
		data, err := gocamel.PayloadBytes(val)
		if err != nil {
			return nil, fmt.Errorf("grpc: %w", err)
		}
		return data, nil
	}
}

// Unmarshal decodes bytes into a message container.
func (RawBytesCodec) Unmarshal(data []byte, v any) error {
	switch target := v.(type) {
	case *[]byte:
		*target = append((*target)[0:0], data...)
		return nil
	case *string:
		*target = string(data)
		return nil
	case proto.Message:
		return proto.Unmarshal(data, target)
	default:
		return fmt.Errorf("grpc: unsupported unmarshal target type %T", v)
	}
}

// Name returns the codec name.
func (RawBytesCodec) Name() string {
	return "rawbytes"
}

// GRPCComponent implements the Camel gRPC component.
type GRPCComponent struct{}

// NewGRPCComponent creates a new GRPCComponent instance.
func NewGRPCComponent() *GRPCComponent {
	return &GRPCComponent{}
}

// CreateEndpoint creates a new GRPCEndpoint from a URI.
// Example URIs:
//
//	grpc://localhost:50051/helloworld.Greeter/SayHello?insecure=true
//	grpc://0.0.0.0:50051/helloworld.Greeter/SayHello
//	grpc://localhost:50051?service=Greeter&method=SayHello
//
// Options:
//
//	service             Service name (overrides the URI path)
//	method              Method name (overrides the URI path)
//	insecure            true to use insecure transport credentials (default: true).
//	                    When false, TLS with a minimum version of 1.2 is used.
//	caCert              Path to a PEM-encoded CA certificate trusted for server
//	                    verification when insecure=false (default: system pool)
//	certFile            Path to a PEM-encoded server TLS certificate required
//	                    by GRPCConsumer when insecure=false (requires keyFile)
//	keyFile             Path to a PEM-encoded server TLS private key required
//	                    by GRPCConsumer when insecure=false (requires certFile)
//	forwardHeaders      Comma-separated allowlist of exchange headers the
//	                    producer forwards as outgoing RPC metadata. When set,
//	                    ONLY these headers are propagated. When unset, all
//	                    non-Camel headers except sensitive credentials
//	                    (Authorization, Cookie, Proxy-Authorization, Set-Cookie,
//	                    WWW-Authenticate) are forwarded.
//	allowHeaderOverride true to let the CamelGrpcMethod header replace the
//	                    configured method (default: false — see GRPCProducer.Send)
func (c *GRPCComponent) CreateEndpoint(uri string) (gocamel.Endpoint, error) {
	u, err := gocamel.ParseURI(uri)
	if err != nil {
		return nil, fmt.Errorf("invalid gRPC URI: %w", err)
	}

	host := u.Host
	if host == "" {
		host = "localhost:50051"
	}

	path := strings.TrimPrefix(u.Path, "/")
	var service, method string
	if path != "" {
		parts := strings.SplitN(path, "/", 2)
		if len(parts) == 2 {
			service = parts[0]
			method = parts[1]
		} else {
			method = parts[0]
		}
	}

	if s := gocamel.GetConfigValue(u, "service"); s != "" {
		service = s
	}
	if m := gocamel.GetConfigValue(u, "method"); m != "" {
		method = m
	}

	isInsecure := true
	if secStr := gocamel.GetConfigValue(u, "insecure"); secStr != "" {
		isInsecure = strings.EqualFold(secStr, "true")
	}

	caCert := gocamel.GetConfigValue(u, "caCert")
	if caCert != "" && isInsecure {
		return nil, fmt.Errorf("invalid gRPC URI: caCert requires insecure=false")
	}
	if !isInsecure {
		if _, err := transportCredentials(host, caCert); err != nil {
			return nil, fmt.Errorf("invalid gRPC URI: %w", err)
		}
	}

	certFile := gocamel.GetConfigValue(u, "certFile")
	keyFile := gocamel.GetConfigValue(u, "keyFile")
	if (certFile != "" || keyFile != "") && isInsecure {
		return nil, fmt.Errorf("invalid gRPC URI: certFile and keyFile require insecure=false")
	}
	if (certFile != "") != (keyFile != "") {
		return nil, fmt.Errorf("invalid gRPC URI: certFile and keyFile must both be set")
	}
	if certFile != "" && keyFile != "" {
		if _, err := serverTransportCredentials(certFile, keyFile); err != nil {
			return nil, fmt.Errorf("invalid gRPC URI: %w", err)
		}
	}

	allowHeaderOverride := false
	if v := gocamel.GetConfigValue(u, "allowHeaderOverride"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			allowHeaderOverride = b
		}
	}

	timeout := 5 * time.Second
	if v := gocamel.GetConfigValue(u, "timeout"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			timeout = d
		}
	}

	return &GRPCEndpoint{
		uri:                 uri,
		target:              host,
		service:             service,
		method:              method,
		insecure:            isInsecure,
		caCert:              caCert,
		certFile:            certFile,
		keyFile:             keyFile,
		timeout:             timeout,
		allowHeaderOverride: allowHeaderOverride,
		forwardHeaders:      parseForwardHeaders(gocamel.GetConfigValue(u, "forwardHeaders")),
	}, nil
}

// transportCredentials builds the TLS transport credentials for a secure
// (insecure=false) client connection. serverName is derived from the target
// host; when caCertPath is set, the PEM file is loaded into a dedicated
// certificate pool, otherwise the system pool is used.
func transportCredentials(target, caCertPath string) (credentials.TransportCredentials, error) {
	serverName, _, err := net.SplitHostPort(target)
	if err != nil {
		serverName = target
	}

	var pool *x509.CertPool
	if caCertPath != "" {
		if !gocamel.IsSafePath(caCertPath, false) {
			return nil, fmt.Errorf("unsafe caCert path %q: directory traversal or null byte", caCertPath)
		}
		// caCertPath is trusted operator configuration from the endpoint URI
		// (like the SFTP private key path), never influenced by exchange data:
		// reading the file it names is the intended behaviour.
		pemBytes, err := os.ReadFile(caCertPath) // #nosec G304
		if err != nil {
			return nil, fmt.Errorf("failed to read caCert file %q: %w", caCertPath, err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("caCert file %q does not contain a valid PEM certificate", caCertPath)
		}
	}

	return credentials.NewTLS(&tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
	}), nil
}

// serverTransportCredentials builds TLS 1.2+ server credentials from the
// configured PEM certificate and private key files.
func serverTransportCredentials(certFile, keyFile string) (credentials.TransportCredentials, error) {
	if !gocamel.IsSafePath(certFile, false) {
		return nil, fmt.Errorf("unsafe certFile path %q: directory traversal or null byte", certFile)
	}
	if !gocamel.IsSafePath(keyFile, false) {
		return nil, fmt.Errorf("unsafe keyFile path %q: directory traversal or null byte", keyFile)
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load server TLS key pair: %w", err)
	}
	return credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}), nil
}

// GRPCEndpoint represents a gRPC client or server endpoint.
type GRPCEndpoint struct {
	uri                 string
	target              string
	service             string
	method              string
	insecure            bool
	caCert              string
	certFile            string
	keyFile             string
	timeout             time.Duration
	allowHeaderOverride bool // opt-in: the CamelGrpcMethod header may replace the configured method
	// forwardHeaders is the optional header allowlist: when non-nil, ONLY the
	// listed headers are forwarded as outgoing metadata; when nil, every
	// non-Camel, non-sensitive header is forwarded.
	forwardHeaders map[string]bool

	clientConn *grpc.ClientConn
	connUsers  int
	consumer   *GRPCConsumer
	mu         sync.Mutex
}

// closeConn decrements the active connection user count and closes the shared
// gRPC client connection when the last user releases it.
func (e *GRPCEndpoint) closeConn() error {
	e.mu.Lock()
	if e.connUsers > 0 {
		e.connUsers--
	}
	if e.connUsers > 0 || e.clientConn == nil {
		e.mu.Unlock()
		return nil
	}
	conn := e.clientConn
	e.clientConn = nil
	e.mu.Unlock()

	return conn.Close()
}

// URI returns the endpoint URI with sensitive parameters masked.
func (e *GRPCEndpoint) URI() string {
	return gocamel.RedactURI(e.uri)
}

// FullMethod returns the full method path "/Service/Method" or "/Method".
func (e *GRPCEndpoint) FullMethod() string {
	if e.service != "" && e.method != "" {
		return fmt.Sprintf("/%s/%s", e.service, e.method)
	}
	if e.method != "" {
		if strings.HasPrefix(e.method, "/") {
			return e.method
		}
		return "/" + e.method
	}
	return ""
}

// CreateProducer creates a GRPCProducer for invoking RPC calls.
func (e *GRPCEndpoint) CreateProducer() (gocamel.Producer, error) {
	return &GRPCProducer{endpoint: e}, nil
}

// CreateConsumer creates a GRPCConsumer for hosting a gRPC server.
func (e *GRPCEndpoint) CreateConsumer(processor gocamel.Processor) (gocamel.Consumer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.consumer != nil {
		return nil, fmt.Errorf("multiple consumers for the same gRPC endpoint are not allowed: %s", e.URI())
	}

	e.consumer = &GRPCConsumer{
		endpoint:  e,
		processor: processor,
	}
	return e.consumer, nil
}

// GRPCProducer invokes remote gRPC services.
type GRPCProducer struct {
	endpoint *GRPCEndpoint
	mu       sync.Mutex
	started  bool
}

// Start establishes the gRPC client connection.
func (p *GRPCProducer) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		return nil
	}

	p.endpoint.mu.Lock()
	defer p.endpoint.mu.Unlock()

	if p.endpoint.clientConn == nil {
		var opts []grpc.DialOption
		if p.endpoint.insecure {
			opts = append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))
		} else {
			creds, err := transportCredentials(p.endpoint.target, p.endpoint.caCert)
			if err != nil {
				return err
			}
			opts = append(opts, grpc.WithTransportCredentials(creds))
		}

		conn, err := grpc.NewClient(p.endpoint.target, opts...)
		if err != nil {
			return fmt.Errorf("grpc client connection error: %w", err)
		}

		p.endpoint.clientConn = conn
	}

	p.endpoint.connUsers++
	p.started = true
	return nil
}

// Stop releases this producer's reference to the shared client connection.
func (p *GRPCProducer) Stop() error {
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil
	}
	p.started = false
	p.mu.Unlock()

	return p.endpoint.closeConn()
}

// Send executes the RPC call and puts response in the Exchange.
func (p *GRPCProducer) Send(exchange *gocamel.Exchange) error {
	if exchange == nil {
		return fmt.Errorf("grpc producer: exchange cannot be nil")
	}

	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if !started {
		return fmt.Errorf("grpc producer is not started or connected")
	}

	p.endpoint.mu.Lock()
	conn := p.endpoint.clientConn
	p.endpoint.mu.Unlock()

	if conn == nil {
		return fmt.Errorf("grpc producer is not started or connected")
	}

	// The CamelGrpcMethod header replaces the configured method, so it is
	// honoured only when the endpoint opts in with allowHeaderOverride=true.
	// Enable it only where headers cannot be influenced by untrusted input:
	// any component that maps external metadata onto headers would otherwise
	// hand an attacker control over which remote procedure gets invoked.
	fullMethod := p.endpoint.FullMethod()
	if p.endpoint.allowHeaderOverride {
		if hMethod, ok := exchange.GetHeaderAsString(CamelGrpcMethod); ok && hMethod != "" {
			if !grpcFullMethodPattern.MatchString(hMethod) {
				return fmt.Errorf("grpc: malformed method in header %s: %q", CamelGrpcMethod, hMethod)
			}
			if strings.HasPrefix(hMethod, "/") {
				fullMethod = hMethod
			} else {
				fullMethod = "/" + hMethod
			}
		}
	}

	if fullMethod == "" {
		return fmt.Errorf("grpc: method is required to invoke an RPC call")
	}

	ctx := exchange.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if p.endpoint.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.endpoint.timeout)
		defer cancel()
	}

	// Propagate metadata headers: Camel-prefixed internal headers and
	// sensitive credential headers are never forwarded; when an explicit
	// forwardHeaders allowlist is configured, only the listed headers remain
	// (sensitive ones stay blocked).
	md := metadata.MD{}
	for name, value := range exchange.In.GetHeaders() {
		if gocamel.IsCamelHeader(name) {
			continue
		}
		lower := strings.ToLower(name)
		if sensitiveOutboundHeaders[lower] || transportHeaders[lower] {
			continue
		}
		values, ok := value.([]string)
		if !ok {
			values = []string{gocamel.FormatValue(value)}
		}
		if p.endpoint.forwardHeaders == nil {
			// A header that nobody asked to forward must not make the call
			// fail. A listed one does: gRPC reports it.
			if !validMetadata(lower, values) {
				gocamel.LogDebug("grpc: header not forwarded: not valid as gRPC metadata", "header", name)
				continue
			}
		} else if !p.endpoint.forwardHeaders[lower] {
			continue
		}
		md.Append(lower, values...)
	}
	if len(md) > 0 {
		ctx = metadata.NewOutgoingContext(ctx, md)
	}

	body := exchange.In.GetBody()
	reqBytes, err := marshalBody(body)
	if err != nil {
		return err
	}

	var respBytes []byte
	var headerMD, trailerMD metadata.MD

	callOpts := []grpc.CallOption{
		grpc.ForceCodec(RawBytesCodec{}),
		grpc.Header(&headerMD),
		grpc.Trailer(&trailerMD),
	}

	err = conn.Invoke(ctx, fullMethod, &reqBytes, &respBytes, callOpts...)
	if err != nil {
		st, _ := status.FromError(err)
		exchange.Out.SetHeader(CamelGrpcStatusCode, int(st.Code()))
		exchange.Out.SetHeader(CamelGrpcStatusDescription, st.Message())
		return fmt.Errorf("grpc invocation error for %s: %w", fullMethod, err)
	}

	exchange.Out.SetHeader(CamelGrpcStatusCode, int(codes.OK))
	exchange.Out.SetHeader(CamelGrpcStatusDescription, "OK")
	exchange.Out.SetBody(respBytes)

	for k, vals := range headerMD {
		// Remote servers must not inject internal Camel* headers into Out.
		if len(vals) > 0 && !gocamel.IsCamelHeader(k) {
			exchange.Out.SetHeader(k, vals[0])
		}
	}

	return nil
}

// marshalBody returns the bytes of a request or response message.
func marshalBody(body any) ([]byte, error) {
	if msg, ok := body.(proto.Message); ok {
		data, err := proto.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal proto body: %w", err)
		}
		return data, nil
	}
	data, err := gocamel.PayloadBytes(body)
	if err != nil {
		return nil, fmt.Errorf("grpc: %w", err)
	}
	return data, nil
}

// GRPCConsumer hosts a gRPC server that dispatches incoming calls to a GoCamel route.
type GRPCConsumer struct {
	endpoint   *GRPCEndpoint
	processor  gocamel.Processor
	mu         sync.Mutex
	transition chan struct{}
	started    bool
	gen        uint64
	server     *grpc.Server
	listener   net.Listener
	addr       string
	stopAfter  func() bool
	wg         sync.WaitGroup
}

// acquireTransition waits for an in-progress Start/Stop and claims the next
// transition. It never holds c.mu while waiting.
func (c *GRPCConsumer) acquireTransition() {
	for {
		c.mu.Lock()
		if c.transition != nil {
			done := c.transition
			c.mu.Unlock()
			<-done
			continue
		}
		c.transition = make(chan struct{})
		c.mu.Unlock()
		return
	}
}

// releaseTransition publishes the final state and wakes Start/Stop waiters.
func (c *GRPCConsumer) releaseTransition() {
	c.mu.Lock()
	close(c.transition)
	c.transition = nil
	c.mu.Unlock()
}

// Start begins listening on the configured address.
func (c *GRPCConsumer) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	c.acquireTransition()
	defer c.releaseTransition()

	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	// Use unknown service handler to receive all RPC calls and forward them to GoCamel
	serverOpts := []grpc.ServerOption{
		grpc.ForceServerCodec(RawBytesCodec{}),
		grpc.UnknownServiceHandler(c.handler),
	}
	if !c.endpoint.insecure {
		if c.endpoint.certFile == "" || c.endpoint.keyFile == "" {
			return fmt.Errorf("grpc consumer: insecure=false requires certFile and keyFile to enable TLS")
		}
		creds, err := serverTransportCredentials(c.endpoint.certFile, c.endpoint.keyFile)
		if err != nil {
			return fmt.Errorf("grpc consumer: %w", err)
		}
		serverOpts = append(serverOpts, grpc.Creds(creds))
	}

	c.endpoint.mu.Lock()
	if c.endpoint.consumer != nil && c.endpoint.consumer != c {
		c.endpoint.mu.Unlock()
		return fmt.Errorf("multiple consumers for the same gRPC endpoint are not allowed: %s", c.endpoint.URI())
	}
	c.endpoint.mu.Unlock()

	c.mu.Lock()
	lis := c.listener
	c.mu.Unlock()

	if lis == nil {
		target := c.endpoint.target
		if !strings.Contains(target, ":") {
			target = ":" + target
		}
		var err error
		lis, err = net.Listen("tcp", target)
		if err != nil {
			return fmt.Errorf("grpc consumer failed to listen on %s: %w", target, err)
		}
	}

	srv := grpc.NewServer(serverOpts...)

	c.endpoint.mu.Lock()
	if c.endpoint.consumer != nil && c.endpoint.consumer != c {
		c.endpoint.mu.Unlock()
		_ = lis.Close()
		return fmt.Errorf("multiple consumers for the same gRPC endpoint are not allowed: %s", c.endpoint.URI())
	}
	c.endpoint.consumer = c
	c.endpoint.mu.Unlock()

	c.mu.Lock()
	c.listener = lis
	c.addr = lis.Addr().String()
	c.server = srv
	c.started = true
	c.gen++
	gen := c.gen
	c.stopAfter = context.AfterFunc(ctx, func() {
		_ = c.stopGeneration(gen)
	})
	c.wg.Add(1)
	c.mu.Unlock()

	go func() {
		defer c.wg.Done()
		_ = srv.Serve(lis)
	}()

	return nil
}

// Stop gracefully shuts down the gRPC server, falling back to a forced Stop()
// if GracefulStop() does not complete within the endpoint timeout.
func (c *GRPCConsumer) Stop() error {
	return c.stopGeneration(0)
}

func (c *GRPCConsumer) stopGeneration(targetGen uint64) error {
	c.acquireTransition()
	defer c.releaseTransition()

	c.mu.Lock()
	if targetGen != 0 && c.gen != targetGen {
		c.mu.Unlock()
		return nil
	}
	if !c.started && c.server == nil && c.listener == nil {
		c.mu.Unlock()
		c.endpoint.mu.Lock()
		if c.endpoint.consumer == c {
			c.endpoint.consumer = nil
		}
		c.endpoint.mu.Unlock()
		return nil
	}
	srv := c.server
	lis := c.listener
	stopAfter := c.stopAfter
	c.server = nil
	c.listener = nil
	c.stopAfter = nil
	c.started = false
	c.mu.Unlock()

	if stopAfter != nil {
		stopAfter()
	}

	if srv != nil {
		timeout := c.endpoint.timeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		stopped := make(chan struct{})
		go func() {
			srv.GracefulStop()
			close(stopped)
		}()
		timer := time.NewTimer(timeout)
		select {
		case <-stopped:
			timer.Stop()
		case <-timer.C:
			srv.Stop()
			<-stopped
		}
	}
	if lis != nil {
		_ = lis.Close()
	}
	c.wg.Wait()

	c.endpoint.mu.Lock()
	if c.endpoint.consumer == c {
		c.endpoint.consumer = nil
	}
	c.endpoint.mu.Unlock()
	return nil
}

// Address returns the actual listening address (useful when port 0 is used in tests).
func (c *GRPCConsumer) Address() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listener != nil {
		return c.listener.Addr().String()
	}
	if c.addr != "" {
		return c.addr
	}
	return c.endpoint.target
}

func (c *GRPCConsumer) handler(srv any, stream grpc.ServerStream) error {
	ctx := stream.Context()
	fullMethod, _ := grpc.MethodFromServerStream(stream)

	var reqBytes []byte
	if err := stream.RecvMsg(&reqBytes); err != nil {
		gocamel.LogError("grpc consumer failed to receive request",
			"uri", c.endpoint.URI(),
			"method", fullMethod,
			"error", err,
		)
		return status.Error(codes.Internal, "failed to receive request")
	}

	exchange := gocamel.NewExchange(ctx)
	exchange.In.SetBody(reqBytes)
	exchange.In.SetHeader(CamelGrpcMethod, fullMethod)

	if md, ok := metadata.FromIncomingContext(ctx); ok {
		for k, vals := range md {
			// A client must not set internal Camel* headers.
			if len(vals) > 0 && !gocamel.IsCamelHeader(k) {
				exchange.In.SetHeader(k, vals[0])
			}
		}
	}

	err := gocamel.CompleteExchange(exchange, gocamel.ProcessSafely(c.processor, exchange))
	if err != nil {
		gocamel.LogError("grpc consumer processing error",
			"uri", c.endpoint.URI(),
			"method", fullMethod,
			"error", err,
			"exchange_id", exchange.ID,
		)
		resp := exchange.GetResponse()
		code := codes.Internal
		cCode, hasCode := resp.GetHeaderAsInt(CamelGrpcStatusCode)
		if hasCode && cCode > int(codes.OK) && cCode <= int(codes.Unauthenticated) {
			code = codes.Code(cCode) // #nosec G115
		}
		// Never leak raw internal route errors to remote callers. Honor an
		// explicit CamelGrpcStatusDescription unless CamelGrpcStatusCode was
		// left at 0 (codes.OK, e.g. from an earlier GRPCProducer success).
		msg := ""
		if !(hasCode && cCode == int(codes.OK)) {
			if desc, ok := resp.GetHeaderAsString(CamelGrpcStatusDescription); ok && desc != "" {
				msg = desc
			}
		}
		if msg == "" {
			if code == codes.Internal {
				msg = "internal server error"
			} else {
				msg = code.String()
			}
		}
		return status.Error(code, msg)
	}

	respBody := exchange.GetResponse().GetBody()
	respBytes, err := marshalBody(respBody)
	if err != nil {
		gocamel.LogError("grpc consumer failed to marshal response",
			"uri", c.endpoint.URI(),
			"method", fullMethod,
			"error", err,
			"exchange_id", exchange.ID,
		)
		return status.Error(codes.Internal, "failed to marshal response")
	}

	if err := stream.SendMsg(&respBytes); err != nil {
		gocamel.LogError("grpc consumer failed to send response",
			"uri", c.endpoint.URI(),
			"method", fullMethod,
			"error", err,
			"exchange_id", exchange.ID,
		)
		return status.Error(codes.Internal, "failed to send response")
	}

	return nil
}
