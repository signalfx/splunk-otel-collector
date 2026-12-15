// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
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

package cyberarkconfigsource

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// fakeRetriever is a test double for the retriever interface. It returns whatever the
// current results function yields and counts invocations.
type fakeRetriever struct {
	result func(call int) (map[string]string, error)
	calls  int
	mu     sync.Mutex
}

func (f *fakeRetriever) retrieve(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.result(f.calls)
}

func (f *fakeRetriever) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newTestSource(r retriever, autoRefresh bool, pollInterval time.Duration) *cyberarkConfigSource {
	return &cyberarkConfigSource{
		logger:       zap.NewNop(),
		retriever:    r,
		autoRefresh:  autoRefresh,
		pollInterval: pollInterval,
	}
}

func TestRetrieve_CacheReuseAcrossSelectors(t *testing.T) {
	fields := map[string]string{"Password": "s3cr3t", "UserName": "svc"}
	r := &fakeRetriever{result: func(int) (map[string]string, error) { return fields, nil }}
	source := newTestSource(r, false, defaultPollInterval)

	// Empty selector -> Password.
	got, err := source.Retrieve(context.Background(), "", nil, nil)
	require.NoError(t, err)
	val, err := got.AsRaw()
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", val)

	// Explicit UserName selector.
	got, err = source.Retrieve(context.Background(), "UserName", nil, nil)
	require.NoError(t, err)
	val, err = got.AsRaw()
	require.NoError(t, err)
	assert.Equal(t, "svc", val)

	// The object is fetched only once regardless of the number of selectors.
	assert.Equal(t, 1, r.callCount())
}

func TestRetrieve_BadSelector(t *testing.T) {
	r := &fakeRetriever{result: func(int) (map[string]string, error) {
		return map[string]string{"Password": "s3cr3t"}, nil
	}}
	source := newTestSource(r, false, defaultPollInterval)

	got, err := source.Retrieve(context.Background(), "Nonexistent", nil, nil)
	require.Error(t, err)
	assert.Nil(t, got)
	var selErr *errBadSelector
	assert.ErrorAs(t, err, &selErr)
}

func TestRetrieve_RetrieverErrorLeavesCacheNil(t *testing.T) {
	wantErr := &retrievalError{kind: failureNotFound}
	r := &fakeRetriever{result: func(int) (map[string]string, error) { return nil, wantErr }}
	source := newTestSource(r, false, defaultPollInterval)

	got, err := source.Retrieve(context.Background(), "", nil, nil)
	require.ErrorIs(t, err, wantErr)
	assert.Nil(t, got)
	assert.Nil(t, source.fields)
}

func TestRetrieve_StaticYieldsNilCloseFunc(t *testing.T) {
	r := &fakeRetriever{result: func(int) (map[string]string, error) {
		return map[string]string{"Password": "s3cr3t"}, nil
	}}
	source := newTestSource(r, false, defaultPollInterval)

	got, err := source.Retrieve(context.Background(), "", nil, func(*confmap.ChangeEvent) {
		t.Fatal("watcher must not be triggered for static config source")
	})
	require.NoError(t, err)
	// A nil close func is a valid no-op close.
	require.NoError(t, got.Close(context.Background()))
}

func TestRetrieve_AutoRefreshEmitsChangeEvent(t *testing.T) {
	// First call returns the original values, later calls return changed values.
	r := &fakeRetriever{result: func(call int) (map[string]string, error) {
		if call == 1 {
			return map[string]string{"Password": "old"}, nil
		}
		return map[string]string{"Password": "new"}, nil
	}}
	source := newTestSource(r, true, 10*time.Millisecond)

	watchCh := make(chan *confmap.ChangeEvent, 1)
	got, err := source.Retrieve(context.Background(), "", nil, func(ce *confmap.ChangeEvent) {
		watchCh <- ce
	})
	require.NoError(t, err)

	select {
	case ce := <-watchCh:
		require.NoError(t, ce.Error)
	case <-time.After(2 * time.Second):
		t.Fatal("expected a change event from the polling watcher")
	}

	require.NoError(t, got.Close(context.Background()))
}

func TestRetrieve_AutoRefreshLogsFailedAttemptsAndWaitsForValidChange(t *testing.T) {
	r := &fakeRetriever{result: func(call int) (map[string]string, error) {
		switch call {
		case 1:
			return map[string]string{"Password": "old", "UserName": "svc", "Name": "original"}, nil
		case 2:
			return nil, &retrievalError{kind: failureTransient, code: "APPAP007E"}
		case 3:
			return nil, &retrievalError{kind: failureRotation}
		case 4:
			return map[string]string{"Password": "new"}, nil // missing referenced UserName
		case 5:
			return map[string]string{"Password": "old", "UserName": "svc", "Name": "irrelevant"}, nil
		default:
			return map[string]string{"Password": "new", "UserName": "svc2"}, nil
		}
	}}
	source := newTestSource(r, true, 10*time.Millisecond)
	core, logs := observer.New(zap.InfoLevel)
	source.logger = zap.New(core)
	events := make(chan *confmap.ChangeEvent, 2)
	watcher := func(event *confmap.ChangeEvent) { events <- event }
	got, err := source.Retrieve(t.Context(), "", nil, watcher)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, got.Close(context.Background())) })
	_, err = source.Retrieve(t.Context(), "UserName", nil, watcher)
	require.NoError(t, err)

	select {
	case event := <-events:
		require.NoError(t, event.Error)
		assert.Equal(t, 6, r.callCount())
	case <-time.After(2 * time.Second):
		t.Fatal("expected one reload event after a valid changed response")
	}
	require.NoError(t, got.Close(t.Context()))
	assert.Empty(t, events)
	entries := logs.FilterLevelExact(zap.ErrorLevel).All()
	require.Len(t, entries, 3)
	assert.Equal(t, string(failureTransient), entries[0].ContextMap()["category"])
	assert.Equal(t, "APPAP007E", entries[0].ContextMap()["cyberark_code"])
	assert.Equal(t, string(failureRotation), entries[1].ContextMap()["category"])
	assert.Equal(t, string(failureProperty), entries[2].ContextMap()["category"])
	assert.Len(t, logs.FilterMessage("CyberArk retrieval recovered").All(), 1)
}

func TestNewRetriever_UnsupportedMode(t *testing.T) {
	_, err := newRetriever(context.Background(), &Config{RetrievalMode: "unsupported"})
	require.Error(t, err)
	var modeErr *errUnsupportedMode
	assert.ErrorAs(t, err, &modeErr)
}

func TestNewConfigSource_UnsupportedModeError(t *testing.T) {
	// An unknown retrieval_mode makes newRetriever fail, exercising newConfigSource's
	// error path.
	source, err := newConfigSource(context.Background(), &Config{RetrievalMode: "unsupported"}, zap.NewNop())
	require.Error(t, err)
	assert.Nil(t, source)
	var modeErr *errUnsupportedMode
	assert.ErrorAs(t, err, &modeErr)
}

func TestNewConfigSource_Success(t *testing.T) {
	source, err := newConfigSource(context.Background(), &Config{
		RetrievalMode: retrievalModeCP,
		BinaryPath:    defaultBinaryPath,
		AppID:         "collector-app",
		Safe:          "DBSecrets",
		Object:        "prod-db",
	}, zap.NewNop())
	require.NoError(t, err)
	assert.NotNil(t, source)
}

func TestRetrieve_AutoRefreshCloseStopsWatcher(t *testing.T) {
	// The retriever always returns the same values, so the watcher never fires a change
	// event; closing the retrieved value must stop the polling goroutine via doneCh.
	r := &fakeRetriever{result: func(int) (map[string]string, error) {
		return map[string]string{"Password": "s3cr3t"}, nil
	}}
	source := newTestSource(r, true, 10*time.Millisecond)

	got, err := source.Retrieve(context.Background(), "", nil, func(*confmap.ChangeEvent) {
		t.Fatal("watcher must not fire when the retrieved values are unchanged")
	})
	require.NoError(t, err)

	// Let the poller tick at least once with unchanged values, then close.
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, got.Close(context.Background()))
}

type retrieveFunc func(context.Context) (map[string]string, error)

func (f retrieveFunc) retrieve(ctx context.Context) (map[string]string, error) { return f(ctx) }

func TestRetrieveCloseCancelsInFlightPoll(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	first := true
	r := retrieveFunc(func(ctx context.Context) (map[string]string, error) {
		if first {
			first = false
			return map[string]string{"Password": "initial"}, nil
		}
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil, ctx.Err()
	})
	source := newTestSource(r, true, time.Millisecond)
	events := make(chan *confmap.ChangeEvent, 1)
	value, err := source.Retrieve(t.Context(), "", nil, func(event *confmap.ChangeEvent) { events <- event })
	require.NoError(t, err)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("watcher did not begin retrieval")
	}
	closeCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	require.NoError(t, value.Close(closeCtx))
	require.NoError(t, value.Close(closeCtx))
	select {
	case <-stopped:
	default:
		t.Fatal("closing the retrieved value did not cancel the poll")
	}
	assert.Empty(t, events)
}

func TestInitialRetrievalRetriesAndLogsRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &fakeRetriever{result: func(call int) (map[string]string, error) {
			if call == 1 {
				return nil, &retrievalError{kind: failureRotation, code: "APPAP282E"}
			}
			return map[string]string{"Password": "recovered"}, nil
		}}
		source := newTestSource(r, false, defaultPollInterval)
		core, logs := observer.New(zap.InfoLevel)
		source.logger = zap.New(core)
		started := time.Now()
		result, err := source.Retrieve(t.Context(), "", nil, nil)
		require.NoError(t, err)
		fields, err := result.AsRaw()
		require.NoError(t, err)
		assert.Equal(t, "recovered", fields)
		assert.Equal(t, initialRetryDelay, time.Since(started))
		assert.Equal(t, 2, r.callCount())
		assert.Len(t, logs.FilterLevelExact(zap.ErrorLevel).FilterField(zap.String("cyberark_code", "APPAP282E")).All(), 1)
	})
}

func TestRetrieveRejectsResponseWithoutPassword(t *testing.T) {
	r := &fakeRetriever{result: func(int) (map[string]string, error) {
		return map[string]string{"UserName": "test-account"}, nil
	}}
	source := newTestSource(r, false, defaultPollInterval)

	_, err := source.Retrieve(t.Context(), "UserName", nil, nil)
	require.ErrorContains(t, err, "invalid_response")
	assert.Nil(t, source.fields)
}

func TestInitialFetchRespectsStartupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &fakeRetriever{result: func(int) (map[string]string, error) {
			return nil, &retrievalError{kind: failureTransient, retryAfter: time.Minute}
		}}
		source := newTestSource(r, false, defaultPollInterval)

		_, err := source.Retrieve(t.Context(), "", nil, nil)
		require.ErrorContains(t, err, "provider_unavailable")
		assert.Equal(t, 1, r.callCount())
	})
}
