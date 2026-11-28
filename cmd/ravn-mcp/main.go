// ravn-mcp exposes the ravn REST API as MCP tools over stateless
// Streamable HTTP plus legacy SSE for GET-only clients (docs/ARCHITECTURE.md §6),
// or — when launched by a local MCP client as a subprocess — over STDIO: plain
// JSON-RPC on stdin/stdout, no port. It is a pure protocol adapter — no SQLite,
// no use cases: env config → apiclient → MCP server → transport (HTTP or stdio).
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/mrhollen/ravn/internal/env"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
	"github.com/mrhollen/ravn/internal/mcp"
)

// version is set at build time: -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	var (
		addr         = flag.String("addr", env.EnvOr("MCP_ADDR", ":9080"), "listen address for the MCP HTTP server, e.g. :9080")
		apiURL       = flag.String("api-url", env.EnvOr("RAVN_API_URL", "http://ravn-server:8080"), "upstream ravn-server API URL")
		token        = flag.String("token", os.Getenv("RAVN_TOKEN"), "bearer token forwarded to ravn-server; gates incoming MCP requests when set")
		agentName    = flag.String("agent-name", env.EnvOr("RAVN_AGENT_NAME", "agent"), "default actor name stamped on tool calls when omitted")
		transport    = flag.String("transport", env.EnvOr("RAVN_MCP_TRANSPORT", "http"), "protocol transport to serve: http (Streamable HTTP + SSE) or stdio (JSON-RPC over stdin/stdout)")
		stdioFlag    = flag.Bool("stdio", false, "serve the stdio transport (shorthand for -transport=stdio)")
		identityOpen = flag.String("identity-open", env.EnvOr("RAVN_IDENTITY_OPEN", "auto"), "identity policy: auto/true/1/yes/on (open — omitted or malformed actors fall back to RAVN_AGENT_NAME, the pre-T6 default) or strict/closed/false/0/no/off (closed — omitted actors require a per-agent Bearer credential; malformed actors error)")
	)
	flag.Parse()

	// Diagnostics go to stderr in BOTH modes. In stdio mode stdout carries the
	// JSON-RPC protocol stream and any stray byte would corrupt it; the SDK's
	// StdioServer error logger also defaults to os.Stderr (NewStdioServer), so
	// nothing other than runStdio's protocol output can ever reach stdout.
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	mode := strings.ToLower(strings.TrimSpace(*transport))
	if *stdioFlag {
		mode = "stdio" // the -stdio flag wins over -transport / RAVN_MCP_TRANSPORT
	}

	// Identity policy (T6). One canonical parser shared with ravn-server so a
	// deployment's notion of "strict" can never drift between the two
	// processes. A typo is a config error: fail fast exactly like an unknown
	// transport.
	idOpen, validIDs, err := mcp.ResolveIdentityOpen(*identityOpen)
	if err != nil {
		logger.Error("invalid identity-open value", "value", *identityOpen, "valid_values", validIDs)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch mode {
	case "stdio":
		// No port is bound: local MCP clients (Claude Desktop, Cursor, IDE
		// extensions) launch us as a subprocess and speak MCP over stdin/stdout.
		mcs := newMCPServer(*apiURL, *token, *agentName, idOpen)
		logger.Info("ravn-mcp running stdio transport", "upstream", *apiURL, "default_actor", *agentName, "identity_open", idOpen)
		if err := runStdio(ctx, os.Stdin, os.Stdout, mcs); err != nil &&
			!errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) {
			logger.Error("stdio server error", "err", err)
			os.Exit(1)
		}
		logger.Info("stopped")
		return
	case "http":
		// default — behavior unchanged from before the stdio transport existed
	default:
		logger.Error("unknown transport", "transport", mode, "valid_transports", []string{"http", "stdio"})
		os.Exit(2)
	}

	handler, streamable, sse := buildHandlerStack(logger, *apiURL, *token, *agentName, idOpen)

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("ravn-mcp listening", "addr", *addr, "upstream", *apiURL, "default_actor", *agentName)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errCh:
		logger.Error("server error", "err", err)
	}

	shutdownServer(logger, srv, streamable, sse, 10*time.Second)
	logger.Info("stopped")
}

// newMCPServer builds the fully-registered MCP server object — upstream API
// client plus all tools, prompts and resources — in exactly ONE place so both
// transports share identical registration: the HTTP path wraps the result in
// StreamableHTTPServer/SSEServer handlers (buildHandlerStack) and the stdio
// path wraps it in a StdioServer (runStdio). No tool is ever registered twice.
func newMCPServer(apiURL, token, agentName string, identityOpen bool) *mcpsrv.MCPServer {
	// The container default actor. RAVN_AGENT_NAME names THIS agent so its
	// claims/attribution survive even on calls where the model forgot to pass
	// an explicit actor (claims key on the name).
	defaultActor := apiclient.Actor{Type: "agent", Name: agentName}

	client := apiclient.New(apiURL, token)

	mcs := mcpsrv.NewMCPServer("ravn", version, mcp.ServerOptions()...)
	// RegisterToolsWithIdentity with identityOpen=true is byte-for-byte the
	// pre-T6 auto registration (same register* calls, same fallbacks);
	// identityOpen=false tightens actor resolution per RAVN_IDENTITY_OPEN=strict.
	mcp.RegisterToolsWithIdentity(mcs, client, defaultActor, identityOpen)
	mcp.RegisterPrompts(mcs, client, defaultActor)
	mcp.RegisterResources(mcs, client)

	return mcs
}

// runStdio serves the MCP server as JSON-RPC over stdin/stdout for the lifetime
// of ctx (or until the client closes its end of the pipe — EOF is a clean stop
// and yields nil). It binds no port. stdout carries ONLY the protocol stream:
// the slog default handler in main() writes to os.Stderr, and the SDK's
// StdioServer error logger defaults to os.Stderr as well (NewStdioServer). The
// reader/writer parameters exist so tests can drive a full handshake through
// in-memory streams without touching the real stdio or opening any socket.
func runStdio(ctx context.Context, stdin io.Reader, stdout io.Writer, s *mcpsrv.MCPServer) error {
	std := mcpsrv.NewStdioServer(s)
	return std.Listen(ctx, stdin, stdout)
}

// buildHandlerStack wires the MCP protocol adapter exactly as production does:
// a fully-registered MCPServer (from newMCPServer) behind both the
// streamable-HTTP and legacy SSE transports, plus the auth/logging/compat
// middleware. It returns the composed http.Handler and the two streaming
// transports so callers can close their sessions on shutdown (see
// shutdownServer).
func buildHandlerStack(logger *slog.Logger, apiURL, token, agentName string, identityOpen bool) (http.Handler, *mcpsrv.StreamableHTTPServer, *mcpsrv.SSEServer) {
	mcs := newMCPServer(apiURL, token, agentName, identityOpen)

	// CORS: ONE origin policy feeds both layers. The SDK transports get it via
	// WithStreamableHTTPCORS/WithSSECORS (Access-Control-* headers on real
	// responses, handled inside each transport), and the WithCORS middleware
	// below gets it for answering preflights before auth can reject them.
	corsOrigins := mcp.CORSAllowedOrigins()

	streamable := mcpsrv.NewStreamableHTTPServer(mcs,
		mcpsrv.WithStateLess(true), // no session state: every request is self-contained — restartable/scaleable
		mcpsrv.WithEndpointPath("/mcp"),
		// ravn is explicitly single-tenant and LAN-local (ARCHITECTURE §1).
		// Agents commonly run on the same host as the server and dial it through
		// a non-localhost Host (LAN IP or hostname) on a loopback listen; the
		// SDK's DNS-rebinding guard would 403 exactly that traffic, so we take
		// the documented escape hatch.
		mcpsrv.WithDisableLocalhostProtection(true),
		// Browser MCP clients (MCP Inspector web UI, browser extensions) are
		// cross-origin; without this the SDK's transports emit no CORS headers
		// and browsers block every call to /mcp.
		mcpsrv.WithStreamableHTTPCORS(mcp.MCPCORSOptions(corsOrigins)...),
		// T6: stamp each incoming request's per-agent Bearer credential into
		// context so the API client forwards IT (not just the static RAVN_TOKEN)
		// and strict-mode actor resolution can see whether one was presented.
		mcp.StreamableCredentialOption(token),
	)

	// Legacy SSE transport for clients that only speak the pre-streamable MCP
	// protocol (opening the session with an HTTP GET to /sse). It shares the same
	// MCPServer/tool registry:
	//   GET  /sse     → open an SSE event stream (canonical legacy endpoint)
	//   POST /message → JSON-RPC into the session advertised by the `endpoint` event
	sse := mcpsrv.NewSSEServer(mcs,
		mcpsrv.WithKeepAlive(true),
		mcpsrv.WithKeepAliveInterval(30*time.Second),   // ping keeps idle streams through proxies
		mcpsrv.WithSSEDisableLocalhostProtection(true), // same LAN-local rationale as the streamable server above
		mcpsrv.WithAppendQueryToMessageEndpoint(),
		mcpsrv.WithSSECORS(mcp.MCPCORSOptions(corsOrigins)...), // same policy as the streamable transport
		// T6: same per-agent credential stamping for the legacy SSE session's
		// POST /message requests (credentialContextFunc also honors the ?token=
		// query fallback the WithAuth gate accepts).
		mcp.SSECredentialOption(token),
	)

	mux := http.NewServeMux()
	mux.Handle("/mcp", streamable) // streamable handles both POST (requests/notifs) and GET (listening stream)
	mux.Handle("/sse", sse.SSEHandler())
	mux.Handle("/message", mcp.MessageHandlerWithSessionFallback(sse.MessageHandler()))
	// Second, independent client for the /healthz upstream probe — same URL
	// and credentials as the one registered inside the MCP server.
	mux.HandleFunc("GET /healthz", mcp.HealthzHandler(apiclient.New(apiURL, token)))

	// CORS sits OUTSIDE auth (but inside the request logger): a preflight
	// OPTIONS carries no Authorization header, so WithCORS must answer it 204
	// before WithAuth can 401 it — otherwise cross-origin browsers fail the
	// handshake the moment RAVN_TOKEN is set. Real (non-preflight) responses
	// keep their CORS headers from the transports; see WithCORS.
	return mcp.WithLogging(logger, mcp.WithCORS(corsOrigins, mcp.WithAuth(token, mcp.WithModernMCPCompat(mux)))), streamable, sse
}

// shutdownServer stops the MCP server in two stages. First, active streaming
// sessions (legacy SSE event streams and streamable-HTTP GET notification
// streams) are closed — these handlers run indefinitely and would otherwise
// block srv.Shutdown for the entire drain window. Both CloseSessions calls
// only signal termination; their in-flight handlers exit asynchronously. Then
// any remaining in-flight handlers drain within timeout, force-closing as a
// last resort.
func shutdownServer(logger *slog.Logger, srv *http.Server, streamable *mcpsrv.StreamableHTTPServer, sse *mcpsrv.SSEServer, timeout time.Duration) {
	logger.Info("closing active SSE/streaming sessions")
	sse.CloseSessions()
	streamable.CloseSessions(context.Background())

	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed; forcing close", "err", err)
		srv.Close()
	}
}
