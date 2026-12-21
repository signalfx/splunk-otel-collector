// Copyright Splunk, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package gnmireceiver

import (
	"context"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aristanetworks/goarista/gnmireverse"
	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
	tpb "github.com/openconfig/grpctunnel/proto/tunnel"
	"github.com/openconfig/grpctunnel/tunnel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/receiver/receivertest"
	conventions "go.opentelemetry.io/otel/semconv/v1.22.0"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	rcvrmetadata "github.com/signalfx/splunk-otel-collector/internal/receiver/gnmireceiver/internal/metadata"
)

type mockGNMIServer struct {
	gnmipb.UnimplementedGNMIServer
	lastReq                *gnmipb.SubscribeRequest
	lastMD                 metadata.MD
	updates                int
	mu                     sync.Mutex
	subscribeHit           atomic.Int32
	failFirst              atomic.Bool
	sendError              bool
	silent                 bool
	overflowAlongsideValid bool
}

func (m *mockGNMIServer) lastRequest() *gnmipb.SubscribeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastReq
}

func (m *mockGNMIServer) lastMetadata() metadata.MD {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastMD
}

func (m *mockGNMIServer) Subscribe(stream gnmipb.GNMI_SubscribeServer) error {
	req, err := stream.Recv()
	if err != nil {
		return err
	}
	md, _ := metadata.FromIncomingContext(stream.Context())
	m.mu.Lock()
	m.lastReq = req
	m.lastMD = md.Copy()
	m.mu.Unlock()
	m.subscribeHit.Add(1)

	if m.failFirst.CompareAndSwap(true, false) {
		return status.Error(codes.Unavailable, "simulated session failure")
	}

	if m.sendError {
		return status.Error(codes.InvalidArgument, "simulated subscription error")
	}
	if m.silent {
		<-stream.Context().Done()
		return nil
	}
	if err := stream.Send(&gnmipb.SubscribeResponse{
		Response: &gnmipb.SubscribeResponse_SyncResponse{SyncResponse: true},
	}); err != nil {
		return err
	}
	if m.overflowAlongsideValid {
		// One notification carrying an overflowing counter64 (in-octets)
		// alongside an otherwise-valid leaf (in-errors) on the same
		// interface. The client must still forward the valid datapoint.
		notif := &gnmipb.Notification{
			Timestamp: time.Now().UnixNano(),
			Update: []*gnmipb.Update{
				{
					Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{
						{Name: "interfaces"},
						{Name: "interface", Key: map[string]string{"name": "eth0"}},
						{Name: "state"},
						{Name: "counters"},
						{Name: "in-octets"},
					}},
					Val: &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: math.MaxUint64}},
				},
				{
					Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{
						{Name: "interfaces"},
						{Name: "interface", Key: map[string]string{"name": "eth0"}},
						{Name: "state"},
						{Name: "counters"},
						{Name: "in-errors"},
					}},
					Val: &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: 3}},
				},
			},
		}
		if err := stream.Send(&gnmipb.SubscribeResponse{
			Response: &gnmipb.SubscribeResponse_Update{Update: notif},
		}); err != nil {
			return err
		}
	}
	for i := 0; i < m.updates; i++ {
		notif := &gnmipb.Notification{
			Timestamp: time.Now().UnixNano(),
			Update: []*gnmipb.Update{{
				Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{
					{Name: "interfaces"},
					{Name: "interface", Key: map[string]string{"name": "eth0"}},
					{Name: "state"},
					{Name: "counters"},
					{Name: "in-octets"},
				}},
				Val: &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: uint64(i)}}, //nolint:gosec // disable G115: loop bound is small and non-negative
			}},
		}
		if err := stream.Send(&gnmipb.SubscribeResponse{
			Response: &gnmipb.SubscribeResponse_Update{Update: notif},
		}); err != nil {
			return err
		}
	}
	<-stream.Context().Done()
	return nil
}

func startMockServer(t *testing.T, srv *mockGNMIServer) (addr string, stop func()) {
	t.Helper()
	lis, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)

	grpcServer := grpc.NewServer()
	gnmipb.RegisterGNMIServer(grpcServer, srv)
	go func() { _ = grpcServer.Serve(lis) }()

	return lis.Addr().String(), grpcServer.Stop
}

func testTarget(endpoint string) TargetConfig {
	tc := NewDefaultTargetConfig()
	tc.ClientConfig.Endpoint = endpoint
	tc.ClientConfig.TLS.Insecure = true
	tc.Redial = time.Second
	tc.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	return tc
}

type tunnelTargetListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *tunnelTargetListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *tunnelTargetListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *tunnelTargetListener) Addr() net.Addr { return &net.TCPAddr{} }

func startTunnelTarget(t *testing.T, endpoint string, target tunnel.Target, srv *mockGNMIServer) func() {
	t.Helper()
	cc, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)

	lis := &tunnelTargetListener{conns: make(chan net.Conn, 1), closed: make(chan struct{})}
	client, err := tunnel.NewClient(tpb.NewTunnelClient(cc), tunnel.ClientConfig{
		RegisterHandler: func(tunnel.Target) error { return nil },
		Handler: func(_ tunnel.Target, rwc io.ReadWriteCloser) error {
			select {
			case lis.conns <- &tunnel.Conn{ReadWriteCloser: rwc}:
				return nil
			case <-lis.closed:
				return rwc.Close()
			}
		},
	}, map[tunnel.Target]struct{}{target: {}})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, client.Register(ctx))

	started := make(chan struct{})
	go func() { defer close(started); client.Start(ctx) }()

	grpcServer := grpc.NewServer()
	gnmipb.RegisterGNMIServer(grpcServer, srv)
	served := make(chan struct{})
	go func() { defer close(served); _ = grpcServer.Serve(lis) }()

	return func() {
		grpcServer.Stop()
		cancel()
		_ = cc.Close()
		<-served
		<-started
	}
}

func TestReceiverStartShutdown(t *testing.T) {
	srv := &mockGNMIServer{updates: 3}
	addr, stop := startMockServer(t, srv)
	defer stop()

	cfg := &Config{Targets: []TargetConfig{testTarget(addr)}}
	sink := new(consumertest.MetricsSink)
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)

	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	req := srv.lastRequest()
	require.NotNil(t, req)
	sl := req.GetSubscribe()
	require.NotNil(t, sl)
	assert.Equal(t, gnmipb.SubscriptionList_STREAM, sl.GetMode())
	require.Len(t, sl.GetSubscription(), 1)

	require.NoError(t, r.Shutdown(context.Background()))
}

func TestReceiverSubscribesThroughGRPCTunnel(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	tunnelEndpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	tunnelConfig := newDefaultTunnelConfig()
	tunnelConfig.NetAddr.Endpoint = tunnelEndpoint
	tunnelConfig.TargetTypes = []string{targetTypeGNMIGNOIInsecure}
	tunnelConfig.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{Tunnel: configoptional.Some(tunnelConfig)}
	sink := new(consumertest.MetricsSink)
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, r.Shutdown(context.Background())) })

	srv := &mockGNMIServer{updates: 3}
	stop := startTunnelTarget(t, tunnelEndpoint, tunnel.Target{ID: "router1", Type: targetTypeGNMIGNOIInsecure}, srv)
	t.Cleanup(stop)

	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	require.Eventually(t, func() bool {
		return sink.DataPointCount() > 0
	}, 2*time.Second, 10*time.Millisecond)

	allMetrics := sink.AllMetrics()
	require.NotEmpty(t, allMetrics)
	serverAddress, ok := allMetrics[0].ResourceMetrics().At(0).Resource().Attributes().Get(string(conventions.ServerAddressKey))
	require.True(t, ok)
	assert.Equal(t, "router1", serverAddress.Str())
}

func TestTunnelTargetTypeFiltering(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	tunnelEndpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	tunnelConfig := newDefaultTunnelConfig()
	tunnelConfig.NetAddr.Endpoint = tunnelEndpoint
	tunnelConfig.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{Tunnel: configoptional.Some(tunnelConfig)}

	core, logs := observer.New(zap.InfoLevel)
	settings := receivertest.NewNopSettings(rcvrmetadata.Type)
	settings.Logger = zap.New(core)

	r := newGNMIReceiver(cfg, settings, new(consumertest.MetricsSink))
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, r.Shutdown(context.Background())) })

	srv := &mockGNMIServer{updates: 1}
	stop := startTunnelTarget(t, tunnelEndpoint, tunnel.Target{ID: "router1", Type: "SSH"}, srv)
	t.Cleanup(stop)

	require.Eventually(t, func() bool {
		return logs.FilterMessage("ignoring gNMI tunnel target with unaccepted type").
			FilterField(zap.String("target_type", "SSH")).Len() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	require.Never(t, func() bool {
		return srv.subscribeHit.Load() > 0
	}, 100*time.Millisecond, 10*time.Millisecond, "an unaccepted target type must not be subscribed to")
}

func TestTunnelTargetDeregistrationStopsSubscription(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	tunnelEndpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	tunnelConfig := newDefaultTunnelConfig()
	tunnelConfig.NetAddr.Endpoint = tunnelEndpoint
	tunnelConfig.TargetTypes = []string{targetTypeGNMIGNOIInsecure}
	tunnelConfig.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{Tunnel: configoptional.Some(tunnelConfig)}

	core, logs := observer.New(zap.InfoLevel)
	settings := receivertest.NewNopSettings(rcvrmetadata.Type)
	settings.Logger = zap.New(core)

	r := newGNMIReceiver(cfg, settings, new(consumertest.MetricsSink))
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, r.Shutdown(context.Background())) })

	srv := &mockGNMIServer{updates: 1}
	target := tunnel.Target{ID: "router1", Type: targetTypeGNMIGNOIInsecure}
	stop := startTunnelTarget(t, tunnelEndpoint, target, srv)

	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	stop()

	require.Eventually(t, func() bool {
		return logs.FilterMessage("gNMI tunnel target deleted").
			FilterField(zap.String("target", "router1")).Len() >= 1
	}, 2*time.Second, 10*time.Millisecond)
}

func TestReceiverShutdownWithOpenTunnelRegistration(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	tunnelEndpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	tunnelConfig := newDefaultTunnelConfig()
	tunnelConfig.NetAddr.Endpoint = tunnelEndpoint
	tunnelConfig.TargetTypes = []string{targetTypeGNMIGNOIInsecure}
	tunnelConfig.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{Tunnel: configoptional.Some(tunnelConfig)}
	sink := new(consumertest.MetricsSink)
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))

	srv := &mockGNMIServer{updates: 3}
	stop := startTunnelTarget(t, tunnelEndpoint, tunnel.Target{ID: "router1", Type: targetTypeGNMIGNOIInsecure}, srv)
	t.Cleanup(stop)

	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, r.Shutdown(ctx))
	assert.Less(t, time.Since(start), shutdownGracePeriod+2*time.Second)
}

func TestTunnelTargetReRegistration(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	tunnelEndpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	tunnelConfig := newDefaultTunnelConfig()
	tunnelConfig.NetAddr.Endpoint = tunnelEndpoint
	tunnelConfig.TargetTypes = []string{targetTypeGNMIGNOIInsecure}
	tunnelConfig.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{Tunnel: configoptional.Some(tunnelConfig)}

	core, logs := observer.New(zap.InfoLevel)
	settings := receivertest.NewNopSettings(rcvrmetadata.Type)
	settings.Logger = zap.New(core)

	r := newGNMIReceiver(cfg, settings, new(consumertest.MetricsSink))
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, r.Shutdown(context.Background())) })

	target := tunnel.Target{ID: "router1", Type: targetTypeGNMIGNOIInsecure}

	srv1 := &mockGNMIServer{updates: 1}
	stop1 := startTunnelTarget(t, tunnelEndpoint, target, srv1)
	require.Eventually(t, func() bool {
		return srv1.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)
	stop1()

	require.Eventually(t, func() bool {
		return logs.FilterMessage("gNMI tunnel target deleted").Len() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	srv2 := &mockGNMIServer{updates: 1}
	stop2 := startTunnelTarget(t, tunnelEndpoint, target, srv2)
	t.Cleanup(stop2)
	require.Eventually(t, func() bool {
		return srv2.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	assert.Len(t, logs.FilterMessage("gNMI tunnel target added").All(), 2,
		"expected one registration log per connect/disconnect/reconnect cycle")
}

func TestTunnelMultipleTargetsConcurrently(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	tunnelEndpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	tunnelConfig := newDefaultTunnelConfig()
	tunnelConfig.NetAddr.Endpoint = tunnelEndpoint
	tunnelConfig.TargetTypes = []string{targetTypeGNMIGNOIInsecure}
	tunnelConfig.Subscriptions = []SubscriptionConfig{{
		Path:           "/interfaces/interface/state/counters",
		Mode:           modeSample,
		SampleInterval: 10 * time.Millisecond,
		Default:        &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{Tunnel: configoptional.Some(tunnelConfig)}

	sink := new(consumertest.MetricsSink)
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, r.Shutdown(context.Background())) })

	srvA := &mockGNMIServer{updates: 1}
	stopA := startTunnelTarget(t, tunnelEndpoint, tunnel.Target{ID: "routerA", Type: targetTypeGNMIGNOIInsecure}, srvA)
	t.Cleanup(stopA)

	srvB := &mockGNMIServer{updates: 1}
	stopB := startTunnelTarget(t, tunnelEndpoint, tunnel.Target{ID: "routerB", Type: targetTypeGNMIGNOIInsecure}, srvB)
	t.Cleanup(stopB)

	require.Eventually(t, func() bool {
		return srvA.subscribeHit.Load() >= 1 && srvB.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	seen := map[string]bool{}
	require.Eventually(t, func() bool {
		clear(seen)
		for _, m := range sink.AllMetrics() {
			rms := m.ResourceMetrics()
			for i := 0; i < rms.Len(); i++ {
				if addr, ok := rms.At(i).Resource().Attributes().Get(string(conventions.ServerAddressKey)); ok {
					seen[addr.Str()] = true
				}
			}
		}
		return seen["routerA"] && seen["routerB"]
	}, 10*time.Second, 10*time.Millisecond, "expected metrics from both concurrently-registered targets")
}

func TestTunnelTargetTypeConstantMatchesProto(t *testing.T) {
	assert.Equal(t, targetTypeGNMIGNOI, tpb.TargetType_GNMI_GNOI.String())
}

func TestSubscriptionEstablishedLoggedOnlyAfterResponse(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	settings := receivertest.NewNopSettings(rcvrmetadata.Type)
	settings.Logger = zap.New(core)

	silentSrv := &mockGNMIServer{silent: true}
	addr, stop := startMockServer(t, silentSrv)
	defer stop()

	target := testTarget(addr)
	cfg := &Config{Targets: []TargetConfig{target}}
	r := newGNMIReceiver(cfg, settings, new(consumertest.MetricsSink))
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return silentSrv.subscribeHit.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)
	assert.Empty(t, logs.FilterMessage("gNMI subscription established").All(),
		"established must not be logged before the target responds")
	require.NoError(t, r.Shutdown(context.Background()))

	core2, logs2 := observer.New(zap.InfoLevel)
	settings2 := receivertest.NewNopSettings(rcvrmetadata.Type)
	settings2.Logger = zap.New(core2)

	srv := &mockGNMIServer{updates: 1}
	addr2, stop2 := startMockServer(t, srv)
	defer stop2()

	cfg2 := &Config{Targets: []TargetConfig{testTarget(addr2)}}
	r2 := newGNMIReceiver(cfg2, settings2, new(consumertest.MetricsSink))
	require.NoError(t, r2.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return len(logs2.FilterMessage("gNMI subscription established").All()) == 1
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, r2.Shutdown(context.Background()))
}

func TestCredentialMetadata(t *testing.T) {
	tests := []struct {
		name             string
		username         string
		password         string
		expectedUser     []string
		expectedPassword []string
	}{
		{
			name:             "username and password",
			username:         "admin",
			password:         "secret",
			expectedUser:     []string{"admin"},
			expectedPassword: []string{"secret"},
		},
		{
			name:             "username only omits password",
			username:         "admin",
			expectedUser:     []string{"admin"},
			expectedPassword: nil,
		},
		{
			name:             "no credentials",
			expectedUser:     nil,
			expectedPassword: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := &mockGNMIServer{updates: 1}
			addr, stop := startMockServer(t, srv)
			defer stop()

			target := testTarget(addr)
			target.Username = configopaque.String(tt.username)
			target.Password = configopaque.String(tt.password)
			cfg := &Config{Targets: []TargetConfig{target}}
			r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), new(consumertest.MetricsSink))

			require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
			require.Eventually(t, func() bool {
				return srv.subscribeHit.Load() >= 1
			}, 3*time.Second, 10*time.Millisecond)
			md := srv.lastMetadata()
			assert.Equal(t, tt.expectedUser, md.Get("username"))
			assert.Equal(t, tt.expectedPassword, md.Get("password"))
			require.NoError(t, r.Shutdown(context.Background()))
		})
	}
}

func TestReceiverEmitsMetricsEndToEnd(t *testing.T) {
	srv := &mockGNMIServer{updates: 3}
	addr, stop := startMockServer(t, srv)
	defer stop()

	sink := new(consumertest.MetricsSink)
	cfg := &Config{Targets: []TargetConfig{testTarget(addr)}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)

	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return sink.DataPointCount() >= 3
	}, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, r.Shutdown(context.Background()))

	metric := sink.AllMetrics()[0].ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0)
	assert.Equal(t, "openconfig.interfaces.interface.state.counters.in-octets", metric.Name())
	assert.Equal(t, "By", metric.Unit())
	require.Equal(t, pmetric.MetricTypeSum, metric.Type())

	dp := metric.Sum().DataPoints().At(0)
	assert.Equal(t, pmetric.NumberDataPointValueTypeInt, dp.ValueType())
	name, ok := dp.Attributes().Get("name")
	require.True(t, ok)
	assert.Equal(t, "eth0", name.Str())
}

func TestReceiverServerIngestsGNMIReverseResponses(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	endpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	gnmiReverseConfig := NewDefaultGNMIReverseConfig()
	gnmiReverseConfig.NetAddr.Endpoint = endpoint
	gnmiReverseConfig.Subscriptions = []SubscriptionConfig{{
		Path:    "/interfaces/interface/state/counters",
		Default: &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{GNMIReverse: &gnmiReverseConfig}
	sink := new(consumertest.MetricsSink)
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, r.Shutdown(context.Background())) })

	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	client := gnmireverse.NewGNMIReverseClient(conn)
	ctx := context.Background()
	publishStream, err := client.Publish(ctx)
	require.NoError(t, err)
	prefix := &gnmipb.Path{Elem: []*gnmipb.PathElem{
		{Name: "interfaces"},
		{Name: "interface", Key: map[string]string{"name": "eth0"}},
		{Name: "state"},
		{Name: "counters"},
	}, Target: "device-1"}
	updateNotification := &gnmipb.Notification{
		Prefix: prefix,
		Update: []*gnmipb.Update{
			{
				Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{{Name: "in-octets"}}},
				Val:  &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: 42}},
			},
			{
				Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{{Name: "out-octets"}}},
				Val:  &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: 84}},
			},
		},
	}
	updateResponse := &gnmipb.SubscribeResponse{
		Response: &gnmipb.SubscribeResponse_Update{Update: updateNotification},
	}
	require.NoError(t, publishStream.Send(updateResponse))
	_, err = publishStream.CloseAndRecv()
	require.NoError(t, err)

	getStream, err := client.PublishGet(ctx)
	require.NoError(t, err)
	getNotification := &gnmipb.Notification{
		Prefix: prefix,
		Update: []*gnmipb.Update{{
			Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{{Name: "in-errors"}}},
			Val:  &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: 7}},
		}},
	}
	require.NoError(t, getStream.Send(&gnmipb.GetResponse{
		Notification: []*gnmipb.Notification{getNotification},
	}))
	_, err = getStream.CloseAndRecv()
	require.NoError(t, err)

	allMetrics := sink.AllMetrics()
	require.Len(t, allMetrics, 2)
	metrics := allMetrics[0].ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics()
	require.Equal(t, 2, metrics.Len())
	serverAddress, ok := allMetrics[0].ResourceMetrics().At(0).Resource().Attributes().Get(string(conventions.ServerAddressKey))
	require.True(t, ok)
	assert.Equal(t, "device-1", serverAddress.Str())
	metric := metrics.At(0)
	assert.Equal(t, "openconfig.interfaces.interface.state.counters.in-octets", metric.Name())
	assert.Equal(t, "By", metric.Unit())
	require.Equal(t, pmetric.MetricTypeSum, metric.Type())
	dp := metric.Sum().DataPoints().At(0)
	assert.Equal(t, int64(42), dp.IntValue())
	name, ok := dp.Attributes().Get("name")
	require.True(t, ok)
	assert.Equal(t, "eth0", name.Str())

	assert.Equal(t, "openconfig.interfaces.interface.state.counters.out-octets", metrics.At(1).Name())
	assert.Equal(t, int64(84), metrics.At(1).Sum().DataPoints().At(0).IntValue())

	getMetrics := allMetrics[1].ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics()
	require.Equal(t, 1, getMetrics.Len())
	assert.Equal(t, "openconfig.interfaces.interface.state.counters.in-errors", getMetrics.At(0).Name())
	assert.Equal(t, int64(7), getMetrics.At(0).Sum().DataPoints().At(0).IntValue())
}

func TestReceiverShutdownWithOpenGNMIReversePublishStream(t *testing.T) {
	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	endpoint := listener.Addr().String()
	require.NoError(t, listener.Close())

	gnmiReverseConfig := NewDefaultGNMIReverseConfig()
	gnmiReverseConfig.NetAddr.Endpoint = endpoint
	gnmiReverseConfig.Subscriptions = []SubscriptionConfig{{
		Path:    "/interfaces/interface/state/counters",
		Default: &MetricConfig{Type: metricTypeSum, Unit: "By"},
	}}
	cfg := &Config{GNMIReverse: &gnmiReverseConfig}
	sink := new(consumertest.MetricsSink)
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))

	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	client := gnmireverse.NewGNMIReverseClient(conn)
	publishStream, err := client.Publish(context.Background())
	require.NoError(t, err)
	prefix := &gnmipb.Path{Elem: []*gnmipb.PathElem{
		{Name: "interfaces"},
		{Name: "interface", Key: map[string]string{"name": "eth0"}},
		{Name: "state"},
		{Name: "counters"},
	}, Target: "device-1"}
	updateNotification := &gnmipb.Notification{
		Prefix: prefix,
		Update: []*gnmipb.Update{
			{
				Path: &gnmipb.Path{Elem: []*gnmipb.PathElem{{Name: "in-octets"}}},
				Val:  &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: 42}},
			},
		},
	}
	updateResponse := &gnmipb.SubscribeResponse{
		Response: &gnmipb.SubscribeResponse_Update{Update: updateNotification},
	}
	require.NoError(t, publishStream.Send(updateResponse))

	require.Eventually(t, func() bool {
		return len(sink.AllMetrics()) > 0
	}, 2*time.Second, 10*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, r.Shutdown(ctx))
	assert.Less(t, time.Since(start), shutdownGracePeriod+2*time.Second)
}

// TestReceiverForwardsPartialSuccessOnParseError covers a review comment on
// PR #7918: a uint64 leaf above math.MaxInt64 (e.g. a wrapped counter64)
// makes parser.parse() return an error, but parse() already keeps every
// update it converted successfully. The client must forward those datapoints
// rather than discarding the whole notification because one leaf failed.
func TestReceiverForwardsPartialSuccessOnParseError(t *testing.T) {
	srv := &mockGNMIServer{overflowAlongsideValid: true}
	addr, stop := startMockServer(t, srv)
	defer stop()

	sink := new(consumertest.MetricsSink)
	cfg := &Config{Targets: []TargetConfig{testTarget(addr)}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), sink)

	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return sink.DataPointCount() > 0
	}, 5*time.Second, 20*time.Millisecond,
		"in-errors datapoint must be forwarded even though in-octets overflowed in the same notification")
	require.NoError(t, r.Shutdown(context.Background()))

	var names []string
	for _, md := range sink.AllMetrics() {
		metrics := md.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics()
		for i := 0; i < metrics.Len(); i++ {
			names = append(names, metrics.At(i).Name())
		}
	}
	assert.Contains(t, names, "openconfig.interfaces.interface.state.counters.in-errors",
		"the valid leaf must not be dropped alongside the overflowing one, got %v", names)
}

func TestReceiverShutdownWithoutStart(t *testing.T) {
	cfg := &Config{Targets: []TargetConfig{testTarget("localhost:1")}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), new(consumertest.MetricsSink))

	require.NoError(t, r.Shutdown(context.Background()))
}

func TestReceiverShutdownWaitsForClientGoroutines(t *testing.T) {
	srv := &mockGNMIServer{updates: 1}
	addr, stop := startMockServer(t, srv)
	defer stop()

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	gated, err := consumer.NewMetrics(func(context.Context, pmetric.Metrics) error {
		once.Do(func() { close(entered) })
		<-release
		return nil
	})
	require.NoError(t, err)

	cfg := &Config{Targets: []TargetConfig{testTarget(addr)}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), gated)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("client never reached ConsumeMetrics")
	}

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- r.Shutdown(context.Background()) }()

	select {
	case <-shutdownDone:
		t.Fatal("Shutdown returned before the in-flight client goroutine finished")
	case <-time.After(50 * time.Millisecond):
	}

	close(release)

	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not return after the client goroutine was unblocked")
	}
}

func TestReceiverRedialsAfterSessionFailure(t *testing.T) {
	srv := &mockGNMIServer{updates: 1}
	srv.failFirst.Store(true)
	addr, stop := startMockServer(t, srv)
	defer stop()

	target := testTarget(addr)
	target.Redial = 100 * time.Millisecond
	cfg := &Config{Targets: []TargetConfig{target}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), new(consumertest.MetricsSink))

	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() >= 2
	}, 5*time.Second, 20*time.Millisecond, "expected the client to redial and re-subscribe")
	require.NoError(t, r.Shutdown(context.Background()))
}

func TestReceiverRedialDisabledStopsAfterFailure(t *testing.T) {
	srv := &mockGNMIServer{}
	srv.failFirst.Store(true)
	addr, stop := startMockServer(t, srv)
	defer stop()

	target := testTarget(addr)
	target.Redial = 0
	cfg := &Config{Targets: []TargetConfig{target}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), new(consumertest.MetricsSink))

	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() == 1
	}, 2*time.Second, 10*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, int32(1), srv.subscribeHit.Load(), "redial is disabled, session must not be retried")
	require.NoError(t, r.Shutdown(context.Background()))
}

func TestSubscriptionErrorEndsSession(t *testing.T) {
	srv := &mockGNMIServer{sendError: true}
	addr, stop := startMockServer(t, srv)
	defer stop()

	target := testTarget(addr)
	target.Redial = 100 * time.Millisecond
	cfg := &Config{Targets: []TargetConfig{target}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), new(consumertest.MetricsSink))

	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.Eventually(t, func() bool {
		return srv.subscribeHit.Load() >= 2
	}, 5*time.Second, 20*time.Millisecond, "error response should end the session and trigger redial")
	require.NoError(t, r.Shutdown(context.Background()))
}

func TestReceiverStartFailsOnInvalidPath(t *testing.T) {
	target := testTarget("localhost:57400")
	target.Subscriptions[0].Path = "/interfaces/interface[]/state"
	cfg := &Config{Targets: []TargetConfig{target}}
	r := newGNMIReceiver(cfg, receivertest.NewNopSettings(rcvrmetadata.Type), new(consumertest.MetricsSink))

	err := r.Start(context.Background(), componenttest.NewNopHost())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid gNMI path")
	require.NoError(t, r.Shutdown(context.Background()))
}

func TestKeyedPathIsParsed(t *testing.T) {
	p, err := parseGNMIPath("openconfig", "/interfaces/interface[name=eth0]/state")
	require.NoError(t, err)
	require.Len(t, p.GetElem(), 3)
	assert.Equal(t, "interface", p.GetElem()[1].GetName())
	assert.Equal(t, map[string]string{"name": "eth0"}, p.GetElem()[1].GetKey())
	assert.Equal(t, "openconfig", p.GetOrigin())
}

func TestBuildSubscribeRequest(t *testing.T) {
	tc := testTarget("localhost:57400")
	tc.Encoding = encodingJSONIETF
	tc.Subscriptions = []SubscriptionConfig{
		{
			Path: "/a/b", Origin: "openconfig", Mode: modeSample, SampleInterval: time.Second,
			Default: &MetricConfig{Type: metricTypeSum},
		},
		{Path: "/c", Mode: modeOnChange, Default: &MetricConfig{Type: metricTypeGauge}},
	}
	c := &gnmiClient{target: &tc}

	req, err := c.buildSubscribeRequest()
	require.NoError(t, err)
	sl := req.GetSubscribe()
	require.NotNil(t, sl)
	assert.Equal(t, gnmipb.SubscriptionList_STREAM, sl.GetMode())
	assert.Equal(t, gnmipb.Encoding_JSON_IETF, sl.GetEncoding())
	require.Len(t, sl.GetSubscription(), 2)

	assert.Equal(t, gnmipb.SubscriptionMode_SAMPLE, sl.GetSubscription()[0].GetMode())
	assert.Equal(t, "openconfig", sl.GetSubscription()[0].GetPath().GetOrigin())
	assert.Equal(t, uint64(time.Second.Nanoseconds()), sl.GetSubscription()[0].GetSampleInterval()) //nolint:gosec // disable G115: constant is positive
	assert.Equal(t, gnmipb.SubscriptionMode_ON_CHANGE, sl.GetSubscription()[1].GetMode())
}

func TestSubscriptionModeMapping(t *testing.T) {
	assert.Equal(t, gnmipb.SubscriptionMode_SAMPLE, subscriptionMode(modeSample))
	assert.Equal(t, gnmipb.SubscriptionMode_ON_CHANGE, subscriptionMode(modeOnChange))
	assert.Equal(t, gnmipb.SubscriptionMode_TARGET_DEFINED, subscriptionMode(modeTargetDefined))
	assert.Equal(t, gnmipb.SubscriptionMode_SAMPLE, subscriptionMode("unknown"))
}

func TestEncodingMapping(t *testing.T) {
	assert.Equal(t, gnmipb.Encoding_PROTO, gnmiEncoding(encodingProto))
	assert.Equal(t, gnmipb.Encoding_JSON, gnmiEncoding(encodingJSON))
	assert.Equal(t, gnmipb.Encoding_JSON_IETF, gnmiEncoding(encodingJSONIETF))
	assert.Equal(t, gnmipb.Encoding_PROTO, gnmiEncoding(""))
}

func TestParseGNMIPath(t *testing.T) {
	p, err := parseGNMIPath("openconfig", "/interfaces/interface/state")
	require.NoError(t, err)
	assert.Equal(t, "openconfig", p.GetOrigin())
	require.Len(t, p.GetElem(), 3)
	assert.Equal(t, "interfaces", p.GetElem()[0].GetName())
	assert.Equal(t, "state", p.GetElem()[2].GetName())

	empty, err := parseGNMIPath("", "/")
	require.NoError(t, err)
	assert.Empty(t, empty.GetElem())
}

func TestParseGNMIPathRejectsMalformed(t *testing.T) {
	_, err := parseGNMIPath("", "/interfaces/interface[]/state")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid gNMI path")
}
