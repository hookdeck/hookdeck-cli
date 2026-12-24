package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListenAcceptsForwardingURL(t *testing.T) {
	tests := []struct {
		name string
		arg  string
		want string
	}{
		{"port", "3000", "http://localhost:3000"},
		{"http URL", "http://localhost:3000/base", "http://localhost:3000/base"},
		{"https URL", "https://example.test", "https://example.test"},
		{"scheme in upper case", "HTTP://localhost:3000", "http://localhost:3000"},
		{"host without a scheme", "localhost:3000", "http://localhost:3000"},
		{"host that starts with http, with a port", "httpbin:8080", "http://httpbin:8080"},
		{"host that starts with http, without a port", "http-echo", "http://http-echo"},
		{"host that starts with http, with a path", "httpbin.internal:8080/post", "http://httpbin.internal:8080/post"},
		{"host that starts with https", "https-proxy:8443", "http://https-proxy:8443"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := newListenCmd()
			require.NoError(t, lc.cmd.Args(lc.cmd, []string{tt.arg}))

			got, err := parseForwardingURL(tt.arg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.String())
		})
	}
}

func TestListenRejectsInvalidForwardingURL(t *testing.T) {
	tests := []struct {
		name    string
		arg     string
		wantErr string
	}{
		{"no host", "http://", "must contain a host"},
		{"query params", "http://localhost:3000?a=b", "cannot contain query params"},
		{"port that is not a number", "localhost:abc", "not a valid port or forwarding URL"},
		{"signed port", "+3000", "not a valid port or forwarding URL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := newListenCmd()
			assert.ErrorContains(t, lc.cmd.Args(lc.cmd, []string{tt.arg}), tt.wantErr)
		})
	}
}
