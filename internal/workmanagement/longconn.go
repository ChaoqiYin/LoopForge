package workmanagement

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentflow/internal/domain"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// LongConnectionOptions configures the Bitable event listener that runs on a
// Management Connection's own application credentials. The listener is skipped
// when an enabled notification Bot already holds a Feishu long connection for
// the same App ID: one application keeps one connection, and that connection
// already carries the Bitable handlers.
type LongConnectionOptions struct {
	// Connections lists configured Management Connections.
	Connections func() ([]domain.ManagementConnection, error)
	// Credentials resolves a connection's own App ID and secret.
	Credentials func(ctx context.Context, conn domain.ManagementConnection) (appID, appSecret string, err error)
	// SharedAppIDs reports App IDs already connected by a notification Bot.
	SharedAppIDs func() (map[string]struct{}, error)
	// RegisterEvents installs the Bitable record and field handlers.
	RegisterEvents func(*dispatcher.EventDispatcher)
	BaseURL        string
	HTTPClient     *http.Client
	Logf           func(format string, args ...any)
	ReconnectDelay time.Duration
	// Start dials one long connection and blocks until ctx ends or the client
	// stops. Tests replace it; production uses the Feishu SDK.
	Start func(ctx context.Context, appID, appSecret string, handler *dispatcher.EventDispatcher) error
}

// LongConnectionManager keeps one Bitable event listener per standalone
// Management Connection. It never starts a second long connection for an
// application that a notification Bot already serves.
type LongConnectionManager struct {
	opts LongConnectionOptions

	mu      sync.Mutex
	ctx     context.Context
	running map[string]*managedLongConnection
}

type managedLongConnection struct {
	fingerprint string
	cancel      context.CancelFunc
	done        chan struct{}
}

// NewLongConnectionManager builds a manager. Connections, Credentials and
// RegisterEvents are required; the rest have production defaults.
func NewLongConnectionManager(opts LongConnectionOptions) *LongConnectionManager {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.ReconnectDelay <= 0 {
		opts.ReconnectDelay = 30 * time.Second
	}
	if opts.Start == nil {
		opts.Start = func(ctx context.Context, appID, appSecret string, handler *dispatcher.EventDispatcher) error {
			clientOpts := []larkws.ClientOption{
				larkws.WithEventHandler(handler),
				larkws.WithAutoReconnect(true),
				larkws.WithLogLevel(larkcore.LogLevelError),
			}
			if strings.TrimSpace(opts.BaseURL) != "" {
				clientOpts = append(clientOpts, larkws.WithDomain(opts.BaseURL))
			}
			if opts.HTTPClient != nil {
				clientOpts = append(clientOpts, larkws.WithHttpClient(opts.HTTPClient))
			}
			return larkws.NewClient(appID, appSecret, clientOpts...).Start(ctx)
		}
	}
	return &LongConnectionManager{opts: opts, running: map[string]*managedLongConnection{}}
}

// Start binds the manager to the process lifetime and reconciles listeners.
func (m *LongConnectionManager) Start(ctx context.Context) {
	if m == nil || m.opts.Connections == nil || m.opts.Credentials == nil || m.opts.RegisterEvents == nil {
		return
	}
	m.mu.Lock()
	if m.ctx != nil {
		m.mu.Unlock()
		return
	}
	m.ctx = ctx
	m.mu.Unlock()
	m.Sync()
	go m.syncLoop(ctx)
}

// syncLoop re-checks the shared-app and credential state. A notification Bot
// added later with the same App ID takes over event delivery, so this listener
// must stop instead of splitting the application's long connection.
func (m *LongConnectionManager) syncLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.Sync()
		}
	}
}

// Sync starts, replaces or stops listeners so they match the enabled
// connections and the current credentials. It is safe to call after saving or
// deleting a connection.
func (m *LongConnectionManager) Sync() {
	if m == nil {
		return
	}
	m.mu.Lock()
	ctx := m.ctx
	m.mu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return
	}
	conns, err := m.opts.Connections()
	if err != nil {
		m.opts.Logf("work management: list connections for Bitable events: %v", err)
		return
	}
	shared := map[string]struct{}{}
	if m.opts.SharedAppIDs != nil {
		if values, err := m.opts.SharedAppIDs(); err == nil {
			shared = values
		} else {
			m.opts.Logf("work management: list shared Feishu apps: %v", err)
		}
	}
	wanted := map[string]bool{}
	for _, conn := range conns {
		if !conn.Enabled || conn.Platform != domain.ManagementPlatformFeishuBitable {
			continue
		}
		appID, secret, err := m.opts.Credentials(ctx, conn)
		appID, secret = strings.TrimSpace(appID), strings.TrimSpace(secret)
		if err != nil || appID == "" || secret == "" {
			if err != nil {
				m.opts.Logf("work management: Bitable credentials for %s: %v", conn.ID, err)
			}
			m.Stop(conn.ID)
			continue
		}
		if _, ok := shared[appID]; ok {
			// The notification Bot connection already carries the Bitable
			// handlers; a second connection would split event delivery.
			m.Stop(conn.ID)
			continue
		}
		wanted[conn.ID] = true
		m.install(ctx, conn.ID, appID, secret)
	}
	m.mu.Lock()
	stale := make([]string, 0)
	for id := range m.running {
		if !wanted[id] {
			stale = append(stale, id)
		}
	}
	m.mu.Unlock()
	for _, id := range stale {
		m.Stop(id)
	}
}

// Stop closes the listener for one connection, if it is running.
func (m *LongConnectionManager) Stop(id string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	conn := m.running[strings.TrimSpace(id)]
	delete(m.running, strings.TrimSpace(id))
	m.mu.Unlock()
	if conn == nil {
		return
	}
	conn.cancel()
	<-conn.done
}

func (m *LongConnectionManager) install(ctx context.Context, id, appID, secret string) {
	fingerprint := appID + "|" + secretDigest(secret)
	m.mu.Lock()
	if current, ok := m.running[id]; ok && current.fingerprint == fingerprint {
		m.mu.Unlock()
		return
	}
	var previous *managedLongConnection
	if current, ok := m.running[id]; ok {
		previous = current
		delete(m.running, id)
	}
	runCtx, cancel := context.WithCancel(ctx)
	next := &managedLongConnection{fingerprint: fingerprint, cancel: cancel, done: make(chan struct{})}
	m.running[id] = next
	m.mu.Unlock()

	if previous != nil {
		previous.cancel()
		<-previous.done
	}
	go func() {
		defer close(next.done)
		m.run(runCtx, id, appID, secret)
	}()
}

func (m *LongConnectionManager) run(ctx context.Context, id, appID, secret string) {
	handler := dispatcher.NewEventDispatcher("", "")
	m.opts.RegisterEvents(handler)
	for ctx.Err() == nil {
		err := m.opts.Start(ctx, appID, secret, handler)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.opts.Logf("work management: Bitable long connection for %s: %v", id, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(m.opts.ReconnectDelay):
		}
	}
}
