package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/stretchr/testify/require"
)

func TestReadOnlySessionDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"READ_ONLY_SIGN_IN","message":"Read only"}`))
	}))
	defer srv.Close()
	base, err := url.Parse(srv.URL)
	require.NoError(t, err)
	p := &Proxy{cfg: &Config{APIClient: &hookdeck.Client{BaseURL: base, APIKey: "restricted-test"}}}
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	_, err = p.createSession(ctx)
	require.ErrorContains(t, err, "Read and write")
	require.ErrorContains(t, err, "hookdeck login --profile")
	require.NotContains(t, err.Error(), "Inspect", "a Gateway-only session has no sandbox to recover")
	require.Equal(t, int32(1), calls.Load())
}
