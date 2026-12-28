package api_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/api/apitest"
)

// These are in the shape of the specification, because the stand-in builds its own
// answers from ur's types.
const proxiesAnswer = `{"clients": [
	{"client_id": "munich-id", "device_id": "munich-device", "network_id": "network", "description": "Munich", "device_name": "Renamed",
		"device_spec": "resident proxy", "create_time": "2026-12-26T19:00:00.5Z", "auth_time": "2026-12-26T19:00:00Z",
		"principal": "ur residential: Munich", "connections": [],
		"proxy_client": {"change_id": 1, "create_time": "2026-12-26T19:00:00Z", "proxy_id": "proxy", "client_id": "munich-id",
			"api_base_url": "https://api.example", "block": "g1", "api_port": 8445, "auth_token": "TheToken",
			"http_proxy_url": "http://connect.example:8080", "https_proxy_url": "https://thetoken.connect.example:8443",
			"socks_proxy_url": "socks5h://connect.example:1080", "instance_id": "instance", "proxy_host": "connect.example",
			"socks_proxy_port": 1080, "http_proxy_port": 8080, "https_proxy_port": 8443, "wg_config": null},
		"exit": {"exit_id": "exit", "country_code": "de", "region": "Bavaria", "city": "Munich", "state": "assigned",
			"replace_mode": "auto", "exit_class": "residential"}},
	{"client_id": "other-id", "device_id": "other-device", "network_id": "network", "description": "", "device_name": "",
		"device_spec": "", "create_time": "2026-10-03T09:00:00Z", "auth_time": "2026-10-03T09:00:00Z"}
], "plan": {"pro": false, "pro_features_enforced": true, "hosted_proxies": "pro_required"}}`

func TestListProxies(test *testing.T) {
	server, client := newServerAndClient(test)
	server.Fail(apitest.PathListProxies, apitest.Fault{Status: http.StatusOK, Body: proxiesAnswer})
	listed, err := client.ListProxies(context.Background())
	if err != nil {
		test.Fatal(err)
	}
	want := api.ProxyList{NeedsPro: true, Proxies: []api.ProxyRecord{
		{
			ClientID: "munich-id", Description: "Munich", DeviceName: "Renamed", Note: "ur residential: Munich",
			CreateTime: time.Date(2026, 12, 26, 19, 0, 0, 5e8, time.UTC),
			Access: &api.ProxyAccess{
				Token: "TheToken", HTTPSURL: "https://thetoken.connect.example:8443", SOCKSURL: "socks5h://connect.example:1080",
			},
			Exit: &api.ProxyExit{CountryCode: "de", Region: "Bavaria", City: "Munich", Class: "residential"},
		},
		{ClientID: "other-id", CreateTime: time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)},
	}}
	if !reflect.DeepEqual(listed, want) {
		test.Fatalf("got  %+v\nwant %+v", listed, want)
	}
	if !listed.Proxies[0].Exit.IsResidentialOnly() {
		test.Error("the first proxy isn't residential only")
	}
}

func TestPlansWithoutHostedProxies(test *testing.T) {
	for plan, want := range map[string]bool{
		`,"plan":{"hosted_proxies":"pro_required"}`: true,
		`,"plan":{"hosted_proxies":"grace"}`:        false,
		`,"plan":{"hosted_proxies":"included"}`:     false,
		`,"plan":{"hosted_proxies":"brand_new"}`:    false,
		`,"plan":{"pro":false}`:                     false,
		`,"plan":null`:                              false,
		``:                                          false,
	} {
		server, client := newServerAndClient(test)
		server.Fail(apitest.PathListProxies, apitest.Fault{Status: http.StatusOK, Body: `{"clients":[]` + plan + `}`})
		if listed, err := client.ListProxies(context.Background()); err != nil || listed.NeedsPro != want {
			test.Errorf("%q gives %+v and %v, want %v", plan, listed, err, want)
		}
	}
}

func TestCreateProxyInTheShapeOfTheSpecification(test *testing.T) {
	server, client := newServerAndClient(test)
	server.Fail(apitest.PathCreateProxy, apitest.Fault{Status: http.StatusOK, Body: `{
		"by_client_jwt": "a secret that ur has no use for", "client_id": "new-id", "proxy_config_result": {
			"keepalive_seconds": 60, "create_time": "2026-12-26T19:00:00Z", "proxy_id": "proxy", "client_id": "new-id",
			"api_base_url": "https://api.example", "block": "g1", "api_port": 8445, "auth_token": "NewToken",
			"http_proxy_url": "http://connect.example:8080", "https_proxy_url": "https://newtoken.connect.example:8443",
			"socks_proxy_url": "", "instance_id": "instance", "proxy_host": "connect.example",
			"socks_proxy_port": 1080, "http_proxy_port": 8080, "https_proxy_port": 8443, "wg_config": null}
	}`})
	record, err := client.CreateProxy(context.Background(), api.NewProxy{
		Name: "Work", Note: "ur residential: Munich", ResidentialOnly: true, Location: &api.Location{
			ID: "munich", Type: api.LocationTypeCity, Name: "Munich", City: "Munich", Region: "Bavaria", Country: "Germany",
			CountryCode: "de", CityLocationID: "munich", RegionLocationID: "bavaria", CountryLocationID: "germany",
		},
	})
	if err != nil {
		test.Fatal(err)
	}
	want := api.ProxyRecord{
		ClientID: "new-id", Description: "Work", DeviceName: "Work", Note: "ur residential: Munich",
		Access: &api.ProxyAccess{Token: "NewToken", HTTPSURL: "https://newtoken.connect.example:8443"},
	}
	if !reflect.DeepEqual(record, want) {
		test.Errorf("got  %+v\nwant %+v", record, want)
	}
	request := server.Requests("/network/auth-client")[0]
	wantBody := `{"description": "Work", "device_spec": "ur", "principal": "ur residential: Munich", "proxy_config": {
		"exit_class": "residential", "initial_device_state": {"location": {
			"connect_location_id": {"location_id": "munich"}, "name": "Munich", "location_type": "city",
			"city": "Munich", "region": "Bavaria", "country": "Germany", "country_code": "de",
			"city_location_id": "munich", "region_location_id": "bavaria", "country_location_id": "germany"}}}}`
	if request.Method != http.MethodPost || !sameJSON(test, request.Body, wantBody) {
		test.Errorf("sent %s %s\nwant POST %s", request.Method, request.Body, wantBody)
	}
}

func TestAnswersWithoutTheirList(test *testing.T) {
	ctx := context.Background()
	for path, testCase := range map[string]struct {
		// list is the key of the list in the answer.
		list string
		ask  func(*api.Client) (count int, err error)
		want string
	}{
		apitest.PathListProxies: {"clients", func(client *api.Client) (int, error) {
			listed, err := client.ListProxies(ctx)
			return len(listed.Proxies), err
		}, "which proxies you have"},
		apitest.PathDevices: {"clients", func(client *api.Client) (int, error) {
			devices, err := client.Devices(ctx)
			return len(devices), err
		}, "which devices you have"},
		apitest.PathCountries: {"locations", func(client *api.Client) (int, error) {
			countries, err := client.Countries(ctx)
			return len(countries), err
		}, "which places there are"},
		apitest.PathSearch: {"locations", func(client *api.Client) (int, error) {
			places, err := client.SearchLocations(ctx, "munich")
			return len(places), err
		}, "which places there are"},
		apitest.PathWallets: {"wallets", func(client *api.Client) (int, error) {
			wallets, err := client.Wallets(ctx)
			return len(wallets), err
		}, "which wallets you have"},
		apitest.PathSharingDays: {"providers", func(client *api.Client) (int, error) {
			days, _, err := client.SharingDays(ctx)
			return len(days), err
		}, "what your devices shared"},
		apitest.PathSharingStatuses: {"providers", func(client *api.Client) (int, error) {
			statuses, err := client.SharingStatuses(ctx)
			return len(statuses.Devices), err
		}, "how your devices are doing"},
		apitest.PathEpochs: {"epochs", func(client *api.Client) (int, error) {
			epochs, err := client.Epochs(ctx, 1)
			return len(epochs.Settled), err
		}, "what you have earned"},
	} {
		server, client := newServerAndClient(test)
		answerWith := func(body string) (int, error) {
			server.Fail(path, apitest.Fault{Status: http.StatusOK, Body: body})
			return testCase.ask(client)
		}
		for _, body := range []string{`{}`, `null`, `{"other":[]}`, `{"error":null}`} {
			if _, err := answerWith(body); err == nil || err.Error() != "URnetwork's answer doesn't say "+testCase.want {
				test.Errorf("%s: %s gives %v, want it to say that %q is missing", path, body, err, testCase.want)
			}
		}
		for _, empty := range []string{`[]`, `null`} {
			if count, err := answerWith(`{"` + testCase.list + `":` + empty + `}`); err != nil || count != 0 {
				test.Errorf("%s: a list that is %s gives %d items and %v, want none", path, empty, count, err)
			}
		}
		if _, err := answerWith(`{"` + testCase.list + `":"text"}`); err == nil || !strings.Contains(err.Error(), "can't read") {
			test.Errorf("%s: a text instead of the list gives %v", path, err)
		}
	}
}

func TestRefusalsThatAreNoObjects(test *testing.T) {
	const noReason = "URnetwork refused the request without saying why"
	for sent, want := range map[string]string{
		`"Something  broke."`: "Something broke.", `""`: noReason, `true`: noReason, `7`: noReason, `[]`: noReason, `{}`: noReason,
		`{"message":7}`:                       noReason,
		`{"message":"Not now.","reason":7}`:   "Not now.",
		`{"reason":["x"],"message":"Never."}`: "Never.",
	} {
		server, client := newServerAndClient(test)
		server.Fail(apitest.PathRemoveProxy, apitest.Fault{Status: http.StatusOK, Body: `{"error":` + sent + `}`})
		err := client.RemoveProxy(context.Background(), "some-proxy")
		var refusal *api.RefusalError
		if !errors.As(err, &refusal) || refusal.Message != want {
			test.Errorf("an error that is %s gives %v, want the refusal %q", sent, err, want)
		}
	}
	server, client := newServerAndClient(test)
	server.Fail(apitest.PathRemoveProxy, apitest.Fault{Status: http.StatusOK, Body: `{"error":null}`})
	if err := client.RemoveProxy(context.Background(), "some-proxy"); err != nil {
		test.Errorf("an error that is null gives %v", err)
	}
}
