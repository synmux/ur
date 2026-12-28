package proxy_test

import (
	"errors"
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
		"token with a full stop in the host name": {
			access: api.ProxyAccess{Token: "Ab.C", HTTPSURL: "https://ab.c.proxy.example:8443"},
			http:   "https://ab.c.proxy.example:8443",
		},
		"host name that only starts like the token": {
			access: api.ProxyAccess{Token: "AbC", HTTPSURL: "https://abcd.proxy.example:8443"},
			http:   "https://AbC:@abcd.proxy.example:8443",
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
		isUnknown       bool
	}{
		"made with ur": {record: api.ProxyRecord{Note: "ur: Munich, Germany"}, want: "Munich, Germany"},
		"residential": {
			record: api.ProxyRecord{Note: "ur residential: Munich, Germany"},
			want:   "Munich, Germany", residentialOnly: true,
		},
		"made elsewhere":    {record: api.ProxyRecord{Note: "someone"}, isUnknown: true},
		"made without note": {isUnknown: true},
		"exit of its own": {
			record: api.ProxyRecord{Note: "someone", Exit: &api.ProxyExit{City: "Munich", CountryCode: "de"}},
			want:   "Munich, DE",
		},
		"residential exit of its own": {
			record: api.ProxyRecord{Note: "someone", Exit: &api.ProxyExit{CountryCode: "de", Class: "residential"}},
			want:   "DE", residentialOnly: true,
		},
		"escape codes": {record: api.ProxyRecord{Note: "ur: \x1b[2JMunich"}, want: "[2JMunich"},
		"number in the name": {
			record: api.ProxyRecord{Note: "ur: San Jose (geoname 5392171), California, United States"},
			want:   "San Jose, California, United States",
		},
		"number in the name of its own exit": {
			record: api.ProxyRecord{Exit: &api.ProxyExit{City: "San Jose (geoname 5392171)", CountryCode: "us"}},
			want:   "San Jose, US",
		},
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
			if converted.IsRecorded == testCase.isUnknown {
				test.Errorf("is recorded = %v, want %v", converted.IsRecorded, !testCase.isUnknown)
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

func TestNumbersOfPlacesStayInTheNoteOnly(test *testing.T) {
	place := &api.Location{ID: "1", Type: api.LocationTypeCity, Name: "San Jose (geoname 5392171)", Region: "California", Country: "United States"}
	if got, want := proxy.NoteFor(place, false), "ur: San Jose (geoname 5392171), California, United States"; got != want {
		test.Errorf("note = %q, want %q", got, want)
	}
	if got, want := proxy.DefaultName(place, nil), "san-jose"; got != want {
		test.Errorf("DefaultName = %q, want %q", got, want)
	}
}

func TestNamesOfPlacesWithLongNames(test *testing.T) {
	place := &api.Location{ID: "1", Type: api.LocationTypeCity, Name: strings.Repeat("abc ", 100)}
	first := proxy.DefaultName(place, nil)
	for _, name := range []string{first, proxy.DefaultName(place, []proxy.Proxy{{Name: first}})} {
		if len(name) > api.MaximumProxyNameLength || !strings.Contains(name, "abc-abc") || strings.Contains(name, "--") {
			test.Errorf("the name is %q", name)
		}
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

func TestFindByWhatANameLooksLike(test *testing.T) {
	proxies := []proxy.Proxy{
		{ID: "aaaa0000-0000", Name: "new-york"},
		{ID: "bbbb0000-0000", Name: "são paulo"},
		{ID: "cccc0000-0000", Name: "São-Paulo"},
		{ID: "dddd0000-0000", Name: "cccc!"},
		{ID: "eeee0000-0000", Name: "ffff!"},
		{ID: "eeee1111-0000", Name: "ffff?"},
		{ID: "ffff0000-0000", Name: "..."},
		{ID: "abab0000-0000", Name: "AAAA0000 0000"},
	}
	for reference, want := range map[string]string{
		"AAAA0000-0000": "aaaa0000-0000", // a whole ID wins over a name that looks like it
		"new york":      "aaaa0000-0000", " New_York ": "aaaa0000-0000",
		"sao paulo": "bbbb0000-0000", "sao-paulo": "cccc0000-0000", // the exact name wins
		"cccc": "dddd0000-0000", // before the start of an ID
		"ffff": "ffff0000-0000", // but never two instead of the one with that ID
	} {
		if found, err := proxy.Find(proxies, reference); err != nil || found.ID != want {
			test.Errorf("Find(%q) = %q, %v, want %q", reference, found.ID, err, want)
		}
	}
	var ambiguous *proxy.AmbiguousError
	if _, err := proxy.Find(proxies, "são/paulo"); !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
		test.Errorf("error = %v, want 2 matches", err)
	}
	var notFound *proxy.NotFoundError
	if _, err := proxy.Find(proxies, "!!!"); !errors.As(err, &notFound) {
		test.Errorf("error = %v, want NotFoundError, because nothing is left of the name", err)
	}
}
