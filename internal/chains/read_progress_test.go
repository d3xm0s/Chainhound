package chains

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// One network is held open while the other completes. The observer's
// write error must reach the remaining HTTP request before this scan returns.
func TestNetworkProgressIsLiveAndCancelsPendingReads(t *testing.T) {
	original := httpClient
	t.Cleanup(func() { httpClient = original })
	started, stopped := make(chan struct{}), make(chan struct{})
	httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "slow.test" {
			select {
			case <-started:
			default:
				close(started)
				<-req.Context().Done()
				close(stopped)
			}
			return nil, req.Context().Err()
		}
		select {
		case <-started:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		body := `{"hash":"` + portalTestAddress + `","coin_balance":"0"}`
		if strings.HasSuffix(req.URL.Path, "/tabs-counters") {
			body = `{"transactions_count":0}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	evm := &EVM{Networks: []evmNetwork{{Name: "fast", Host: "https://fast.test"}, {Name: "slow", Host: "https://slow.test"}}}
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	disconnected := errors.New("writer disconnected")
	count := 0
	_, _, err := evm.NetworkActivityProgress(ctx, portalTestAddress, func(stage, network string) error {
		count++
		if network != "fast" || stage != "balance" {
			t.Fatalf("unexpected completion %s %s", network, stage)
		}
		return disconnected
	})
	if !errors.Is(err, disconnected) || count != 1 {
		t.Fatalf("got %d completions, error %v", count, err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("cancelled scan returned with an active balance request")
	}
}
