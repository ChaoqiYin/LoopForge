package workmanagement

import (
	"context"
	"sync"
	"testing"
	"time"

	"agentflow/internal/domain"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
)

type longConnStart struct {
	appID  string
	secret string
	done   <-chan struct{}
}

type longConnFixture struct {
	mu          sync.Mutex
	connections []domain.ManagementConnection
	secrets     map[string]string
	shared      map[string]struct{}
	started     chan longConnStart
}

func newLongConnFixture() *longConnFixture {
	return &longConnFixture{
		secrets: map[string]string{},
		shared:  map[string]struct{}{},
		started: make(chan longConnStart, 16),
	}
}

func (f *longConnFixture) setConnections(conns ...domain.ManagementConnection) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connections = conns
}

func (f *longConnFixture) setSecret(connID, secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[connID] = secret
}

func (f *longConnFixture) manager() *LongConnectionManager {
	return NewLongConnectionManager(LongConnectionOptions{
		Connections: func() ([]domain.ManagementConnection, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return append([]domain.ManagementConnection(nil), f.connections...), nil
		},
		Credentials: func(_ context.Context, conn domain.ManagementConnection) (string, string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return conn.AppID, f.secrets[conn.ID], nil
		},
		SharedAppIDs: func() (map[string]struct{}, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			out := map[string]struct{}{}
			for appID := range f.shared {
				out[appID] = struct{}{}
			}
			return out, nil
		},
		RegisterEvents: func(*dispatcher.EventDispatcher) {},
		ReconnectDelay: time.Hour,
		Start: func(ctx context.Context, appID, secret string, _ *dispatcher.EventDispatcher) error {
			f.started <- longConnStart{appID: appID, secret: secret, done: ctx.Done()}
			<-ctx.Done()
			return ctx.Err()
		},
	})
}

func waitStarted(t *testing.T, ch <-chan longConnStart, appID string) longConnStart {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case started := <-ch:
			if started.appID == appID {
				return started
			}
		case <-deadline:
			t.Fatalf("long connection for %s did not start", appID)
		}
	}
}

func assertNoStart(t *testing.T, ch <-chan longConnStart, appID string) {
	t.Helper()
	select {
	case started := <-ch:
		t.Fatalf("unexpected long connection for %s", started.appID)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestLongConnectionStartsOnlyStandaloneConnections(t *testing.T) {
	fixture := newLongConnFixture()
	fixture.setConnections(
		domain.ManagementConnection{ID: "standalone", Platform: domain.ManagementPlatformFeishuBitable, AppID: "cli_standalone", Enabled: true},
		domain.ManagementConnection{ID: "shared", Platform: domain.ManagementPlatformFeishuBitable, AppID: "cli_shared", Enabled: true},
		domain.ManagementConnection{ID: "disabled", Platform: domain.ManagementPlatformFeishuBitable, AppID: "cli_disabled", Enabled: false},
	)
	fixture.setSecret("standalone", "secret-a")
	fixture.setSecret("shared", "secret-b")
	fixture.setSecret("disabled", "secret-c")
	fixture.shared["cli_shared"] = struct{}{}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := fixture.manager()
	manager.Start(ctx)

	started := waitStarted(t, fixture.started, "cli_standalone")
	select {
	case <-started.done:
		t.Fatal("standalone listener stopped unexpectedly")
	default:
	}
	assertNoStart(t, fixture.started, "cli_shared")
	assertNoStart(t, fixture.started, "cli_disabled")
}

func TestLongConnectionRestartsOnSecretChangeAndStopsWhenDisabled(t *testing.T) {
	fixture := newLongConnFixture()
	conn := domain.ManagementConnection{ID: "conn", Platform: domain.ManagementPlatformFeishuBitable, AppID: "cli_conn", Enabled: true}
	fixture.setConnections(conn)
	fixture.setSecret("conn", "first")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := fixture.manager()
	manager.Start(ctx)

	first := waitStarted(t, fixture.started, "cli_conn")
	fixture.setSecret("conn", "second")
	manager.Sync()
	second := waitStarted(t, fixture.started, "cli_conn")
	if second.secret != "second" {
		t.Fatalf("restarted with %q, want the new secret", second.secret)
	}
	select {
	case <-first.done:
	case <-time.After(2 * time.Second):
		t.Fatal("old listener must stop after the credential change")
	}

	conn.Enabled = false
	fixture.setConnections(conn)
	manager.Sync()
	select {
	case <-second.done:
	case <-time.After(2 * time.Second):
		t.Fatal("listener must stop when the connection is disabled")
	}
}

func TestLongConnectionStopsWhenAppBecomesShared(t *testing.T) {
	fixture := newLongConnFixture()
	fixture.setConnections(domain.ManagementConnection{ID: "conn", Platform: domain.ManagementPlatformFeishuBitable, AppID: "cli_conn", Enabled: true})
	fixture.setSecret("conn", "secret")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := fixture.manager()
	manager.Start(ctx)
	started := waitStarted(t, fixture.started, "cli_conn")

	fixture.mu.Lock()
	fixture.shared["cli_conn"] = struct{}{}
	fixture.mu.Unlock()
	manager.Sync()
	select {
	case <-started.done:
	case <-time.After(2 * time.Second):
		t.Fatal("listener must stop when a notification Bot owns the App ID")
	}
}
