package apitest_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
)

const token = "good-token"

// send asks for a new device, and returns the status and the body of the answer.
func send(test *testing.T, server *apitest.Server, key, name string) (int, string) {
	test.Helper()
	body := strings.NewReader(`{"description":"` + name + `","device_spec":"ur"}`)
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL+apitest.PathCreateDevice, body)
	if err != nil {
		test.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	contents, err := io.ReadAll(response.Body)
	if err != nil {
		test.Fatal(err)
	}
	return response.StatusCode, string(contents)
}

func TestIdempotencyKeys(test *testing.T) {
	server := apitest.NewServer(test)
	server.Accept(token)
	for _, key := range []string{"fifteen-letters", strings.Repeat("k", 256), "sixteen letters and a space"} {
		status, body := send(test, server, key, "one")
		if status != http.StatusBadRequest || !strings.Contains(body, `"idempotency_key_invalid"`) {
			test.Errorf("the key %q gives HTTP %d: %s", key, status, body)
		}
	}
	if made := server.Devices(); len(made) != 0 {
		test.Errorf("a wrong key made %+v", made)
	}

	key := strings.Repeat("k", 16)
	_, first := send(test, server, key, "one")
	if status, again := send(test, server, key, "one"); status != http.StatusOK || again != first {
		test.Errorf("a repeat gives HTTP %d: %s, want %s", status, again, first)
	}
	if status, body := send(test, server, key, "two"); status != http.StatusUnprocessableEntity || !strings.Contains(body, `"idempotency_key_reused"`) {
		test.Errorf("the same key for another device gives HTTP %d: %s", status, body)
	}
	if made := server.Devices(); len(made) != 1 {
		test.Errorf("one key made %+v", made)
	}
	// Without a key, the real API can't tell a repeat from a new request.
	for range 2 {
		if status, body := send(test, server, "", "one"); status != http.StatusOK {
			test.Errorf("without a key: HTTP %d: %s", status, body)
		}
	}
	if made := server.Devices(); len(made) != 3 {
		test.Errorf("two requests without a key made %+v", made)
	}
}

func TestPlanWithoutHostedProxies(test *testing.T) {
	server := apitest.NewServer(test)
	server.Accept(token)
	client, err := api.New(server.URL, token)
	if err != nil {
		test.Fatal(err)
	}
	server.AddProxy("one", "", time.Now())
	for status, needsPro := range map[string]bool{
		apitest.HostedProxiesIncluded: false, apitest.HostedProxiesGrace: false, apitest.HostedProxiesNeedPro: true,
	} {
		server.SetHostedProxies(status)
		if listed, err := client.ListProxies(context.Background()); err != nil || listed.NeedsPro != needsPro || len(listed.Proxies) == 0 {
			test.Errorf("%s: the list is %+v, %v", status, listed, err)
		}
		_, err := client.CreateProxy(context.Background(), api.NewProxy{Name: "two"})
		var refusal *api.RefusalError
		isRefused := errors.As(err, &refusal) && refusal.HostedProxiesNeedPro()
		if isRefused != needsPro || !needsPro && err != nil {
			test.Errorf("%s: a new proxy gives %v", status, err)
		}
	}
}
