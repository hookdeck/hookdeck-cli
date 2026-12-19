package hookdeck

import (
	"context"
	"fmt"
	"io"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsNotFoundError_410Gone(t *testing.T) {
	require.True(t, IsNotFoundError(&APIError{StatusCode: http.StatusGone, Message: "gone"}))
	require.False(t, IsNotFoundError(&APIError{StatusCode: http.StatusInternalServerError, Message: "err"}))
}

func TestIsUnauthorizedError(t *testing.T) {
	require.True(t, IsUnauthorizedError(&APIError{StatusCode: http.StatusUnauthorized, Message: "Unauthorized"}))
	require.True(t, IsUnauthorizedError(&APIError{
		StatusCode: http.StatusUnauthorized,
		Message:    "unexpected http status code: 401, raw response body: Unauthorized",
	}))
	require.True(t, IsUnauthorizedError(fmt.Errorf("wrapped: %w", &APIError{StatusCode: http.StatusUnauthorized})))
	require.True(t, IsUnauthorizedError(fmt.Errorf("unexpected http status code: 401, raw response body: Unauthorized")))
	require.False(t, IsUnauthorizedError(&APIError{StatusCode: http.StatusForbidden, Message: "nope"}))
	require.False(t, IsUnauthorizedError(nil))
	require.False(t, IsUnauthorizedError(fmt.Errorf("network down")))
}

func TestPerformRequest_ParamsEncoding_Delete(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/delete", r.URL.Path)
		require.Equal(t, "key_a=value_a&key_b=value_b", r.URL.RawQuery)

		body, err := ioutil.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, "", string(body))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)
	client := Client{
		BaseURL: baseURL,
	}

	params := url.Values{}
	params.Add("key_a", "value_a")
	params.Add("key_b", "value_b")

	req := &http.Request{
		Method: http.MethodDelete,
		URL: &url.URL{
			Scheme:   baseURL.Scheme,
			Host:     baseURL.Host,
			Path:     "/delete",
			RawQuery: params.Encode(),
		},
	}
	resp, err := client.PerformRequest(context.TODO(), req)
	require.NoError(t, err)

	defer resp.Body.Close()
}

func TestPerformRequest_ParamsEncoding_Get(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/get", r.URL.Path)
		require.Equal(t, "key_a=value_a&key_b=value_b", r.URL.RawQuery)

		body, err := ioutil.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, "", string(body))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)
	client := Client{
		BaseURL: baseURL,
	}

	params := url.Values{}
	params.Add("key_a", "value_a")
	params.Add("key_b", "value_b")

	req := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			Scheme:   baseURL.Scheme,
			Host:     baseURL.Host,
			Path:     "/get",
			RawQuery: params.Encode(),
		},
	}

	resp, err := client.PerformRequest(context.TODO(), req)
	require.NoError(t, err)

	defer resp.Body.Close()
}

func TestPerformRequest_ParamsEncoding_Post(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/post", r.URL.Path)
		require.Equal(t, "", r.URL.RawQuery)

		body, err := ioutil.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, "key_a=value_a&key_b=value_b", string(body))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)
	client := Client{
		BaseURL: baseURL,
	}

	params := url.Values{}
	params.Add("key_a", "value_a")
	params.Add("key_b", "value_b")

	req := &http.Request{
		Method: http.MethodPost,
		URL: &url.URL{
			Scheme: baseURL.Scheme,
			Host:   baseURL.Host,
			Path:   "/post",
		},
		Body: io.NopCloser(strings.NewReader(params.Encode())),
	}

	resp, err := client.PerformRequest(context.TODO(), req)
	require.NoError(t, err)

	defer resp.Body.Close()
}

func TestPerformRequest_ApiKey_Provided(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Basic c2tfdGVzdF8xMjM0Og==", r.Header.Get("Authorization"))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)
	client := Client{
		BaseURL: baseURL,
		APIKey:  "sk_test_1234",
	}

	req := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			Scheme: baseURL.Scheme,
			Host:   baseURL.Host,
			Path:   "/get",
		},
	}

	resp, err := client.PerformRequest(context.TODO(), req)
	require.NoError(t, err)

	defer resp.Body.Close()
}

func TestPerformRequest_ApiKey_Omitted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "", r.Header.Get("Authorization"))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)
	client := Client{
		BaseURL: baseURL,
	}

	req := &http.Request{
		Method: http.MethodGet,
		URL: &url.URL{
			Scheme: baseURL.Scheme,
			Host:   baseURL.Host,
			Path:   "/get",
		},
	}

	resp, err := client.PerformRequest(context.TODO(), req)
	require.NoError(t, err)

	defer resp.Body.Close()
}

func TestPerformRequest_ConfigureFunc(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "2019-07-10", r.Header.Get("Hookdeck-Version"))
	}))
	defer ts.Close()

	baseURL, _ := url.Parse(ts.URL)
	client := Client{
		BaseURL: baseURL,
	}

	req := &http.Request{
		Method: http.MethodGet,
		Header: http.Header{
			"Hookdeck-Version": []string{"2019-07-10"},
		},
		URL: &url.URL{
			Scheme: baseURL.Scheme,
			Host:   baseURL.Host,
			Path:   "/get",
		},
	}

	resp, err := client.PerformRequest(context.TODO(), req)
	require.NoError(t, err)

	defer resp.Body.Close()
}

// The project goes out under the namespaced X-Hookdeck-Team-ID, the name core
// reads first on every route. A request with no project names none.
func TestPerformRequest_ProjectHeader(t *testing.T) {
	var got http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	baseURL, _ := url.Parse(ts.URL)

	for name, projectID := range map[string]string{"selected": "tm_1", "none": ""} {
		t.Run(name, func(t *testing.T) {
			client := Client{BaseURL: baseURL, APIKey: "k", ProjectID: projectID}
			req := &http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: baseURL.Scheme, Host: baseURL.Host, Path: "/get"}}
			resp, err := client.PerformRequest(context.TODO(), req)
			require.NoError(t, err)
			resp.Body.Close()

			require.Equal(t, projectID, got.Get("X-Hookdeck-Team-ID"))
			require.Empty(t, got.Get("X-Team-ID"), "the legacy name is not sent: core accepts the namespaced one on every route")
		})
	}
}
