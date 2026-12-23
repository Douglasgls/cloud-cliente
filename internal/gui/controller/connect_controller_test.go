package controller

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"cloud-client/internal/cloud"
	"cloud-client/internal/config"
	"cloud-client/internal/network"
)

type stubRuntimeMgr struct{}

func (s *stubRuntimeMgr) Prepare() error                             { return nil }
func (s *stubRuntimeMgr) IsPrepared() bool                           { return true }
func (s *stubRuntimeMgr) EnsureDaemonRunning(context.Context) error  { return nil }
func (s *stubRuntimeMgr) PrintDebugInfo(context.Context) error       { return nil }
func (s *stubRuntimeMgr) StopDaemon() error                          { return nil }
func (s *stubRuntimeMgr) RuntimeDir() string                         { return "" }
func (s *stubRuntimeMgr) StateDir() string                           { return "" }
func (s *stubRuntimeMgr) SocketPath() string                         { return "" }
func (s *stubRuntimeMgr) Socks5Addr() string                         { return "127.0.0.1:1055" }
func (s *stubRuntimeMgr) TailscalePath() string                      { return "" }
func (s *stubRuntimeMgr) TailscaledPath() string                     { return "" }
func (s *stubRuntimeMgr) DaemonPID() int                             { return 0 }
func (s *stubRuntimeMgr) IsDaemonRunning() bool                      { return true }

type stubTailscaleSvc struct{}

func (s *stubTailscaleSvc) Up(context.Context, string, string, string) error { return nil }
func (s *stubTailscaleSvc) Down(context.Context) error                       { return nil }
func (s *stubTailscaleSvc) Logout(context.Context) error                     { return nil }
func (s *stubTailscaleSvc) Status(context.Context) (string, error)           { return "100.64.0.10 client", nil }
func (s *stubTailscaleSvc) Version(context.Context) (string, error)          { return "1.106.4", nil }
func (s *stubTailscaleSvc) IP(context.Context) (string, error)               { return "100.64.0.10", nil }

type noopOSDNS struct{}

func (n *noopOSDNS) Enable(string) error { return nil }
func (n *noopOSDNS) Disable() error      { return nil }

type dynamicCloudClient struct {
	mu    sync.Mutex
	calls int
	resp  *cloud.EndpointsResponse
	err   error
}

func (c *dynamicCloudClient) Connect(context.Context, string) (*cloud.ConnectResponse, error) {
	return &cloud.ConnectResponse{
		ConnectionID: "conn-1",
		Hostname:     "app1",
		TailscaleIP:  "100.64.0.1",
		LoginServer:  "https://headscale.example",
		PreauthKey:   "key-123",
	}, nil
}

func (c *dynamicCloudClient) Confirm(context.Context, string, string) (*cloud.ConfirmResponse, error) {
	return &cloud.ConfirmResponse{}, nil
}

func (c *dynamicCloudClient) GetNetworkEndpoints(context.Context, string) (*cloud.EndpointsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	return c.resp, nil
}

func (c *dynamicCloudClient) setEndpoints(resp *cloud.EndpointsResponse, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resp = resp
	c.err = err
}

func (c *dynamicCloudClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func TestConnectAsync_DNSSyncSurvivesAfterConnectAndStopsOnDisconnect(t *testing.T) {
	// Start with an initial sync failure to verify background recovery
	mockCloud := &dynamicCloudClient{
		err: errors.New("temporary network glitch"),
	}

	registry := network.NewEndpointRegistry(nil)
	cloudSync := network.NewCloudSync(mockCloud, registry, "", 40*time.Millisecond, nil)
	resolver := network.NewDNSResolver(registry, nil)
	listenAddr := "127.0.0.1:15354"
	dnsServer := network.NewDNSServer(listenAddr, resolver, nil)
	nm := network.NewNetworkManagerWithComponents(registry, cloudSync, dnsServer, &noopOSDNS{}, listenAddr, nil)

	ctrl := NewConnectController(
		&config.Config{},
		nil,
		&stubRuntimeMgr{},
		mockCloud,
		&stubTailscaleSvc{},
		nil,
		nil,
		nil,
		nil,
	)
	ctrl.newNetworkMgr = func() *network.NetworkManager { return nm }

	doneCh := make(chan error, 1)
	ctrl.ConnectAsync(
		"test-token",
		nil,
		func(info *ConnectionInfo) { doneCh <- nil },
		func(err error) { doneCh <- err },
	)

	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("ConnectAsync failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ConnectAsync")
	}

	// 1. Recover from initial sync error and resolve a newly added container
	mockCloud.setEndpoints(&cloud.EndpointsResponse{
		Version: 2,
		Endpoints: []cloud.NetworkEndpoint{
			{Hostname: "novo", FQDN: "novo.interno", TailscaleIP: "100.64.0.20", Status: "online"},
		},
	}, nil)

	waitFor(t, 2*time.Second, func() bool {
		ep, ok := registry.GetByFQDN("novo.interno")
		return ok && ep.TailscaleIP.String() == "100.64.0.20"
	}, "expected background sync to recover and resolve novo.interno -> 100.64.0.20")

	// 2. Update existing container IP and verify background sync picks up the new IP
	mockCloud.setEndpoints(&cloud.EndpointsResponse{
		Version: 3,
		Endpoints: []cloud.NetworkEndpoint{
			{Hostname: "novo", FQDN: "novo.interno", TailscaleIP: "100.64.0.99", Status: "online"},
		},
	}, nil)

	waitFor(t, 2*time.Second, func() bool {
		ep, ok := registry.GetByFQDN("novo.interno")
		return ok && ep.TailscaleIP.String() == "100.64.0.99"
	}, "expected background sync to update novo.interno -> 100.64.0.99")

	// 3. Disconnect must stop the background polling loop
	if err := ctrl.Disconnect(context.Background()); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}

	time.Sleep(100 * time.Millisecond)
	callsAfterDisconnect := mockCloud.callCount()
	time.Sleep(150 * time.Millisecond)
	if mockCloud.callCount() != callsAfterDisconnect {
		t.Errorf("expected background sync to stop after Disconnect; calls grew from %d to %d", callsAfterDisconnect, mockCloud.callCount())
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(msg)
}
