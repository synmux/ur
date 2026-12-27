package proxy_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/proxy"
)

func TestFromRecordURLs(test *testing.T) {
	cases := map[string]struct {
		access api.ProxyAccess
		http   string
		socks  string
	}{
		"token in the host name": {
			access: api.ProxyAccess{Token: "AbC", HTTPSURL: "https://abc.proxy.example:8443", SOCKSURL: "socks5h://proxy.example:1080"},
			http:   "https://abc.proxy.example:8443",
			socks:  "socks5h://AbC:x@proxy.example:1080",
		},
		"token sent apart": {
			access: api.ProxyAccess{Token: "AbC", HTTPSURL: "https://proxy.example:8443"},
			http:   "https://AbC:@proxy.example:8443",
		},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			converted, err := proxy.FromRecord(api.ProxyRecord{Access: &testCase.access})
			if err != nil {
				test.Fatal(err)
			}
			if converted.HTTPURL != testCase.http || converted.SOCKSURL != testCase.socks {
				test.Errorf("HTTP = %q, SOCKS = %q", converted.HTTPURL, converted.SOCKSURL)
			}
		})
	}
}

func TestFromRecordKeepsSecretsOutOfErrors(test *testing.T) {
	for _, access := range []api.ProxyAccess{
		{Token: "secret", HTTPSURL: "https://secret.proxy example:%zz"},
		{HTTPSURL: "https://proxy.example:8443"},
		{Token: "secret", HTTPSURL: "https://secret.proxy.example/\u009b2J"},
		{Token: "secret", SOCKSURL: "socks5h://proxy.example/?\u202e"},
	} {
		_, err := proxy.FromRecord(api.ProxyRecord{ClientID: "the-id", Access: &access})
		if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "the-id") {
			test.Errorf("error = %v, want one that names only the ID", err)
		}
	}
}

func TestNameFallsBackToTheDescription(test *testing.T) {
	for deviceName, want := range map[string]string{"device": "device", "": "description", " \x1b": "description"} {
		converted, err := proxy.FromRecord(api.ProxyRecord{DeviceName: deviceName, Description: "description"})
		if err != nil || converted.Name != want {
			test.Errorf("a device called %q gave %q, %v, want %q", deviceName, converted.Name, err, want)
		}
	}
}

func TestRecordedChoices(test *testing.T) {
	cases := map[string]struct {
		record          api.ProxyRecord
		want            string
		residentialOnly bool
	}{
		"made with ur": {record: api.ProxyRecord{DeviceSpec: "ur: Munich, Germany"}, want: "Munich, Germany"},
		"residential": {
			record: api.ProxyRecord{DeviceSpec: "ur residential: Munich, Germany"},
			want:   "Munich, Germany", residentialOnly: true,
		},
		"made elsewhere": {record: api.ProxyRecord{DeviceSpec: "web"}},
		"exit of its own": {
			record: api.ProxyRecord{DeviceSpec: "web", Exit: &api.ProxyExit{City: "Munich", CountryCode: "de"}},
			want:   "Munich, DE",
		},
		"residential exit of its own": {
			record: api.ProxyRecord{DeviceSpec: "web", Exit: &api.ProxyExit{CountryCode: "de", Class: "residential"}},
			want:   "DE", residentialOnly: true,
		},
		"escape codes": {record: api.ProxyRecord{DeviceSpec: "ur: \x1b[2JMunich"}, want: "[2JMunich"},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			converted, err := proxy.FromRecord(testCase.record)
			if err != nil || converted.Location != testCase.want {
				test.Errorf("location = %q, %v, want %q", converted.Location, err, testCase.want)
			}
			if converted.ResidentialOnly != testCase.residentialOnly {
				test.Errorf("residential only = %v, want %v", converted.ResidentialOnly, testCase.residentialOnly)
			}
		})
	}
}

func TestSpecForFitsAndSurvives(test *testing.T) {
	long := strings.Repeat("é", 40)
	cases := map[string]struct {
		place           *api.Location
		residentialOnly bool
		want            string
	}{
		"best available":             {want: "Best available"},
		"best available residential": {residentialOnly: true, want: "Best available"},
		"city": {
			place: &api.Location{Type: api.LocationTypeCity, Name: "Munich", Region: "Bavaria", Country: "Germany"},
			want:  "Munich, Bavaria, Germany",
		},
		"long region": {
			place: &api.Location{Type: api.LocationTypeCity, Name: "Munich", Region: long + long, Country: "Germany"},
			want:  "Munich, Germany",
		},
		"long everything": {
			place: &api.Location{Type: api.LocationTypeCity, Name: long, Region: long, Country: long},
			want:  long + ", " + strings.Repeat("é", 17) + "…",
		},
		"long everything residential": {
			place:           &api.Location{Type: api.LocationTypeCity, Name: long, Region: long, Country: long},
			residentialOnly: true,
			want:            long + ", " + strings.Repeat("é", 5) + "…",
		},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			spec := proxy.SpecFor(testCase.place, testCase.residentialOnly)
			if length := len([]rune(spec)); length > api.MaximumProxySpecLength {
				test.Errorf("spec has %d characters, over the limit of %d", length, api.MaximumProxySpecLength)
			}
			converted, err := proxy.FromRecord(api.ProxyRecord{DeviceSpec: spec})
			if err != nil || converted.Location != testCase.want {
				test.Errorf("location = %q, %v, want %q", converted.Location, err, testCase.want)
			}
			if converted.ResidentialOnly != testCase.residentialOnly {
				test.Errorf("residential only = %v, want %v", converted.ResidentialOnly, testCase.residentialOnly)
			}
		})
	}
}

func TestFetchProxiesBelongToOnePlaceAndKind(test *testing.T) {
	long := strings.Repeat("é", 40)
	places := map[string]*api.Location{
		"best available": nil,
		"country":        {ID: "1", Type: api.LocationTypeCountry, Name: "Georgia", Country: "Georgia"},
		"state":          {ID: "2", Type: api.LocationTypeRegion, Name: "Georgia", Region: "Georgia", Country: "United States"},
		// These differ only in a part that doesn't fit.
		"long region":        {ID: "3", Type: api.LocationTypeCity, Name: "Munich", Region: long, Country: "Germany"},
		"another region":     {ID: "4", Type: api.LocationTypeCity, Name: "Munich", Region: long + "!", Country: "Germany"},
		"long everything":    {ID: "5", Type: api.LocationTypeCity, Name: long, Region: long, Country: long},
		"another everything": {ID: "6", Type: api.LocationTypeCity, Name: long, Region: long, Country: long + "!"},
	}
	var records []api.ProxyRecord
	owners := map[string]string{}
	for name, place := range places {
		for _, residentialOnly := range []bool{false, true} {
			if _, found := proxy.FindForFetch(records, place, residentialOnly); found {
				test.Errorf("%s, residential=%v, got the proxy of another place", name, residentialOnly)
			}
			wanted := proxy.NewForFetch(place, residentialOnly, nil)
			if length := len([]rune(wanted.Spec)); length > api.MaximumProxySpecLength {
				test.Errorf("spec %q has %d characters, over the limit of %d", wanted.Spec, length, api.MaximumProxySpecLength)
			}
			owner := fmt.Sprintf("%s, residential=%v", name, residentialOnly)
			if wanted.Location != place || wanted.ResidentialOnly != residentialOnly {
				test.Errorf("%s: the new proxy is %+v", owner, wanted)
			}
			owners[owner] = wanted.Spec
			record := api.ProxyRecord{ClientID: owner, DeviceSpec: wanted.Spec}
			records = append(records, record)
			converted, err := proxy.FromRecord(record)
			if err != nil || converted.ResidentialOnly != residentialOnly || converted.Location == "" {
				test.Errorf("%s is listed as %+v, %v", owner, converted, err)
			}
		}
	}
	for name, place := range places {
		for _, residentialOnly := range []bool{false, true} {
			owner := fmt.Sprintf("%s, residential=%v", name, residentialOnly)
			if found, _ := proxy.FindForFetch(records, place, residentialOnly); found.ClientID != owner {
				test.Errorf("%s got the proxy of %q, stored as %q", owner, found.ClientID, owners[owner])
			}
		}
	}
	ordinary := []api.ProxyRecord{{DeviceSpec: proxy.SpecFor(nil, false)}, {DeviceSpec: proxy.SpecFor(nil, true)}}
	if found, isFound := proxy.FindForFetch(ordinary, nil, false); isFound {
		test.Errorf("a fetch would use %+v, which the user made for something else", found)
	}
}

func TestFetchUsesTheOldestProxy(test *testing.T) {
	now := time.Now()
	spec := proxy.NewForFetch(nil, false, nil).Spec
	found, _ := proxy.FindForFetch([]api.ProxyRecord{
		{ClientID: "new", DeviceSpec: spec, CreateTime: now},
		{ClientID: "old", DeviceSpec: spec, CreateTime: now.Add(-time.Hour)},
		{ClientID: "other", DeviceSpec: "web", CreateTime: now.Add(-2 * time.Hour)},
	}, nil, false)
	if found.ClientID != "old" {
		test.Errorf("found %q, want the older proxy", found.ClientID)
	}
}

func TestFromRecordsPutsTheOldestFirst(test *testing.T) {
	now := time.Now()
	proxies, err := proxy.FromRecords([]api.ProxyRecord{
		{ClientID: "new", CreateTime: now}, {ClientID: "old", CreateTime: now.Add(-time.Hour)},
	})
	if err != nil || len(proxies) != 2 || proxies[0].ID != "old" {
		test.Errorf("FromRecords = %+v, %v", proxies, err)
	}
}

func TestDefaultName(test *testing.T) {
	existing := []proxy.Proxy{{Name: "Germany"}, {Name: "germany-2"}, {Name: "best-available"}}
	cases := map[string]struct {
		place *api.Location
		want  string
	}{
		"taken twice":     {place: &api.Location{Name: "Germany"}, want: "germany-3"},
		"free":            {place: &api.Location{Name: "São Paulo"}, want: "sao-paulo"},
		"best available":  {want: "best-available-2"},
		"nothing to type": {place: &api.Location{Name: "..."}, want: "proxy"},
	}
	for name, testCase := range cases {
		test.Run(name, func(test *testing.T) {
			if got := proxy.DefaultName(testCase.place, existing); got != testCase.want {
				test.Errorf("DefaultName = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestIsNameTaken(test *testing.T) {
	existing := []proxy.Proxy{{ID: "aaaa-1111", Name: "Work"}}
	for name, want := range map[string]bool{"work": true, "AAAA-1111": true, "aaaa": false, "home": false} {
		if got := proxy.IsNameTaken(name, existing); got != want {
			test.Errorf("IsNameTaken(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestFind(test *testing.T) {
	proxies := []proxy.Proxy{
		{ID: "aaaa1111-0000", Name: "germany"},
		{ID: "aaaa2222-0000", Name: "work"},
		{ID: "bbbb0000-0000", Name: "Work"},
		{ID: "cccc0000-0000", Name: "aaaa1111-0000"},
		{ID: "dddd0000-0000", Name: "bbbb"},
	}
	for reference, want := range map[string]string{
		"Germany": "aaaa1111-0000", " germany ": "aaaa1111-0000",
		"AAAA1111-0000": "aaaa1111-0000", // a whole ID wins over a name
		"bbbb":          "dddd0000-0000", // a name wins over part of an ID
		"aaaa2":         "aaaa2222-0000",
	} {
		if found, err := proxy.Find(proxies, reference); err != nil || found.ID != want {
			test.Errorf("Find(%q) = %q, %v, want %q", reference, found.ID, err, want)
		}
	}
	for _, reference := range []string{"work", "aaaa"} {
		var ambiguous *proxy.AmbiguousError
		if _, err := proxy.Find(proxies, reference); !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
			test.Errorf("Find(%q) = %v, want 2 matches", reference, err)
		}
	}
	for _, reference := range []string{"", "ccc", "france"} {
		var notFound *proxy.NotFoundError
		if _, err := proxy.Find(proxies, reference); !errors.As(err, &notFound) {
			test.Errorf("Find(%q) = %v, want NotFoundError", reference, err)
		}
	}
}
