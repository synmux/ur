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
		access  api.ProxyAccess
		http    string
		private string
		socks   string
	}{
		"token in the host name": {
			access:  api.ProxyAccess{Token: "AbC", HTTPSURL: "https://abc.proxy.example:8443", SOCKSURL: "socks5h://proxy.example:1080"},
			http:    "https://abc.proxy.example:8443",
			private: "https://AbC:@proxy.example:8443",
			socks:   "socks5h://AbC:x@proxy.example:1080",
		},
		"token with a full stop in the host name": {
			access:  api.ProxyAccess{Token: "Ab.C", HTTPSURL: "https://ab.c.proxy.example:8443"},
			http:    "https://ab.c.proxy.example:8443",
			private: "https://Ab.C:@proxy.example:8443",
		},
		"host name that only starts like the token": {
			access:  api.ProxyAccess{Token: "AbC", HTTPSURL: "https://abcd.proxy.example:8443"},
			http:    "https://AbC:@abcd.proxy.example:8443",
			private: "https://AbC:@abcd.proxy.example:8443",
		},
		"token sent apart": {
			access:  api.ProxyAccess{Token: "AbC", HTTPSURL: "https://proxy.example:8443"},
			http:    "https://AbC:@proxy.example:8443",
			private: "https://AbC:@proxy.example:8443",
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
			if converted.PrivateHTTPURL != testCase.private {
				test.Errorf("the private address is %q, want %q", converted.PrivateHTTPURL, testCase.private)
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
		"made with ur": {record: api.ProxyRecord{Note: "ur: Munich, Germany"}, want: "Munich, Germany"},
		"residential": {
			record: api.ProxyRecord{Note: "ur residential: Munich, Germany"},
			want:   "Munich, Germany", residentialOnly: true,
		},
		"made elsewhere": {record: api.ProxyRecord{Note: "someone"}},
		"exit of its own": {
			record: api.ProxyRecord{Note: "someone", Exit: &api.ProxyExit{City: "Munich", CountryCode: "de"}},
			want:   "Munich, DE",
		},
		"residential exit of its own": {
			record: api.ProxyRecord{Note: "someone", Exit: &api.ProxyExit{CountryCode: "de", Class: "residential"}},
			want:   "DE", residentialOnly: true,
		},
		"escape codes": {record: api.ProxyRecord{Note: "ur: \x1b[2JMunich"}, want: "[2JMunich"},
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

func TestNotesFitAndSurvive(test *testing.T) {
	long := strings.Repeat("é", 65) // 130 bytes
	for want, place := range map[string]*api.Location{
		"Best available":           nil,
		"Munich, Bavaria, Germany": {ID: "1", Type: api.LocationTypeCity, Name: "Munich", Region: "Bavaria", Country: "Germany"},
		"Munich, " + long:          {ID: "2", Type: api.LocationTypeRegion, Name: "Munich", Country: long},
		"3":                        {ID: "3", Type: api.LocationTypeCity, Name: long, Region: long, Country: "Germany"},
	} {
		for _, residentialOnly := range []bool{false, true} {
			note := proxy.NoteFor(place, residentialOnly)
			if len(note) > api.MaximumProxyNoteLength {
				test.Errorf("note %q has %d bytes, over the limit of %d", note, len(note), api.MaximumProxyNoteLength)
			}
			converted, err := proxy.FromRecord(api.ProxyRecord{Note: note})
			if err != nil || converted.Location != want || converted.ResidentialOnly != residentialOnly {
				test.Errorf("note %q gave %+v, %v, want %q and residential only = %v", note, converted, err, want, residentialOnly)
			}
		}
	}
}

func TestKeptProxiesBelongToOnePurposePlaceAndKind(test *testing.T) {
	long := strings.Repeat("é", 120) // 240 bytes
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
	purposes := map[string]proxy.Purpose{
		"fetch": proxy.ForFetch, "mux": proxy.ForMux(1), "second mux": proxy.ForMux(2), "twenty-second mux": proxy.ForMux(22),
	}
	records := []api.ProxyRecord{{ClientID: "ordinary", Note: proxy.NoteFor(nil, false)}, {ClientID: "ordinary", Note: proxy.NoteFor(nil, true)}}
	forEach := func(check func(owner string, purpose proxy.Purpose, place *api.Location, residentialOnly bool)) {
		for purposeName, purpose := range purposes {
			for placeName, place := range places {
				for _, residentialOnly := range []bool{false, true} {
					check(fmt.Sprintf("%s, %s, residential=%v", purposeName, placeName, residentialOnly), purpose, place, residentialOnly)
				}
			}
		}
	}
	forEach(func(owner string, purpose proxy.Purpose, place *api.Location, residentialOnly bool) {
		if found := proxy.FindKept(records, purpose, place, residentialOnly); len(found) > 0 {
			test.Errorf("%s would use the proxies of others: %+v", owner, found)
		}
		wanted := proxy.NewKept(purpose, place, residentialOnly, nil)
		if len(wanted.Note) > api.MaximumProxyNoteLength {
			test.Errorf("note %q has %d bytes, over the limit of %d", wanted.Note, len(wanted.Note), api.MaximumProxyNoteLength)
		}
		if wanted.Location != place || wanted.ResidentialOnly != residentialOnly {
			test.Errorf("%s: the new proxy is %+v", owner, wanted)
		}
		record := api.ProxyRecord{ClientID: owner, Note: wanted.Note}
		records = append(records, record)
		converted, err := proxy.FromRecord(record)
		if err != nil || converted.ResidentialOnly != residentialOnly || converted.Location == "" {
			test.Errorf("%s is listed as %+v, %v", owner, converted, err)
		}
	})
	forEach(func(owner string, purpose proxy.Purpose, place *api.Location, residentialOnly bool) {
		if found := proxy.FindKept(records, purpose, place, residentialOnly); len(found) != 1 || found[0].ClientID != owner {
			test.Errorf("%s found %+v", owner, found)
		}
	})
	for purposeName, purpose := range purposes {
		for _, record := range records {
			if belongs := strings.HasPrefix(record.ClientID, purposeName+", "); purpose.Fits(record) != belongs {
				test.Errorf("%s fits the proxy of %q = %v", purposeName, record.ClientID, !belongs)
			}
		}
	}
}

func TestNamesOfKeptProxies(test *testing.T) {
	germany := &api.Location{ID: "1", Type: api.LocationTypeCountry, Name: "Germany", Country: "Germany"}
	existing := []proxy.Proxy{{Name: "ur-mux-germany"}}
	for want, name := range map[string]string{
		"ur-fetch-germany":                    proxy.NewKept(proxy.ForFetch, germany, false, existing).Name,
		"ur-fetch-best-available-residential": proxy.NewKept(proxy.ForFetch, nil, true, existing).Name,
		"ur-mux-germany-2":                    proxy.NewKept(proxy.ForMux(1), germany, false, existing).Name,
		"ur-mux-3-germany":                    proxy.NewKept(proxy.ForMux(3), germany, false, existing).Name,
	} {
		if name != want {
			test.Errorf("the name is %q, want %q", name, want)
		}
	}
}

func TestNamesOfPlacesWithLongNames(test *testing.T) {
	place := &api.Location{ID: "1", Type: api.LocationTypeCity, Name: strings.Repeat("abc ", 100)}
	existing := []proxy.Proxy{{Name: proxy.NewKept(proxy.ForMux(22), place, true, nil).Name}}
	for _, name := range []string{
		proxy.NewKept(proxy.ForMux(22), place, true, existing).Name, proxy.DefaultName(place, existing),
	} {
		if len(name) > api.MaximumProxyNameLength || !strings.Contains(name, "abc-abc") || strings.Contains(name, "--") {
			test.Errorf("the name is %q", name)
		}
	}
}

func TestTheOldestKeptProxyComesFirst(test *testing.T) {
	now := time.Now()
	note := proxy.NewKept(proxy.ForFetch, nil, false, nil).Note
	found := proxy.FindKept([]api.ProxyRecord{
		{ClientID: "new", Note: note, CreateTime: now},
		{ClientID: "old", Note: note, CreateTime: now.Add(-time.Hour)},
		{ClientID: "other", Note: "someone", CreateTime: now.Add(-2 * time.Hour)},
	}, proxy.ForFetch, nil, false)
	if len(found) != 2 || found[0].ClientID != "old" {
		test.Errorf("found %+v, want the older proxy first", found)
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
