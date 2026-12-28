package exit

import (
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"

	"github.com/synmux/ur/internal/api"
)

func TestDevicesURL(test *testing.T) {
	for address, want := range map[string]string{
		api.DefaultBaseURL:             "wss://connect.bringyour.com",
		"https://api.example.com/":     "wss://connect.example.com",
		"https://beta-api.example.com": "wss://beta-connect.example.com",
	} {
		if got, err := devicesURL(address); err != nil || got != want {
			test.Errorf("devicesURL(%q) = %q, %v, want %q", address, got, err, want)
		}
	}
	for _, address := range []string{"http://localhost:1234", "http://127.0.0.1", "https://api", "https://myapi.example.com", "https://ur.example.com", "://"} {
		if got, err := devicesURL(address); err == nil {
			test.Errorf("devicesURL(%q) = %q, want an error", address, got)
		}
	}
}

func TestConnectLocations(test *testing.T) {
	best, err := connectLocationFor(nil)
	if err != nil || !best.ConnectLocationId.BestAvailable || best.ConnectLocationId.LocationId != nil {
		test.Errorf("the best available is %+v, %v", best, err)
	}

	const city, region, country = "0190a1b2-0000-7000-8000-000000000001", "0190a1b2-0000-7000-8000-000000000002", "0190a1b2-0000-7000-8000-000000000003"
	place := api.Location{
		ID: city, Type: api.LocationTypeCity, Name: "Berlin", City: "Berlin", Region: "State of Berlin", Country: "Germany", CountryCode: "de",
		CityLocationID: city, RegionLocationID: region, CountryLocationID: country,
	}
	berlin, err := connectLocationFor(&place)
	if err != nil {
		test.Fatal(err)
	}
	if berlin.ConnectLocationId.BestAvailable || berlin.ConnectLocationId.LocationId.String() != city ||
		berlin.CityLocationId.String() != city || berlin.RegionLocationId.String() != region || berlin.CountryLocationId.String() != country {
		test.Errorf("the IDs are %+v", berlin)
	}
	if berlin.LocationType != sdk.LocationTypeCity || berlin.Name != "Berlin" || berlin.CountryCode != "de" {
		test.Errorf("Berlin is %+v", berlin)
	}

	germany, err := connectLocationFor(&api.Location{ID: country, Type: api.LocationTypeCountry, Name: "Germany", CountryLocationID: country})
	if err != nil || germany.CityLocationId != nil || germany.RegionLocationId != nil || germany.LocationType != sdk.LocationTypeCountry {
		test.Errorf("Germany is %+v, %v", germany, err)
	}
	for _, broken := range []api.Location{{Name: "Nowhere"}, {ID: "nonsense", Name: "Nowhere"}, {ID: city, RegionLocationID: "nonsense"}} {
		if place, err := connectLocationFor(&broken); err == nil {
			test.Errorf("%+v became %+v, want an error", broken, place)
		}
	}
}

func TestTroubles(test *testing.T) {
	for reason, want := range map[string]error{
		connect.WindowStallPlatformUnreachable:   ErrCutOff,
		connect.WindowStallProvidersUnresponsive: ErrNoAnswer,
		connect.WindowStallRateLimited:           ErrTooOften,
		connect.WindowStallAuthFailing:           ErrNotAllowed,
		connect.WindowStallDeviceClockWrong:      ErrWrongClock,
		"":                                       nil,
		"something new":                          nil,
	} {
		if got := troubleFor(reason); !errors.Is(got, want) {
			test.Errorf("troubleFor(%q) = %v, want %v", reason, got, want)
		}
	}
}

func TestPingPackets(test *testing.T) {
	ping := Ping{Address: netip.MustParseAddr("1.1.1.1"), Flow: 1025, Sequence: 3}
	packet, err := pingPacket(ping)
	if err != nil {
		test.Fatal(err)
	}
	// Whoever adds up a header with a good checksum gets nothing, and URnetwork has to be
	// able to read the packet.
	if left := checksum(packet[:20]); left != 0 {
		test.Errorf("the checksum of the header is off by %d", left)
	}
	path, err := connect.ParseIpPath(packet)
	if err != nil || path.Protocol != connect.IpProtocolIcmp || path.SourcePort != 1025 || !path.DestinationIp.Equal(ping.Address.AsSlice()) {
		test.Errorf("URnetwork reads the packet as %+v, %v", path, err)
	}
	if answer, isAnswer := parsePingAnswer(packet); isAnswer {
		test.Errorf("the ping itself was taken for the answer %+v", answer)
	}

	// An answer has the addresses the other way round, and another type.
	answer := slices.Clone(packet)
	copy(answer[12:16], packet[16:20])
	copy(answer[16:20], packet[12:16])
	answer[20] = 0
	if got, isAnswer := parsePingAnswer(answer); !isAnswer || got != ping {
		test.Errorf("the answer is %+v, %v, want %+v", got, isAnswer, ping)
	}
	otherProtocol, brokenHeader := slices.Clone(answer), slices.Clone(answer)
	otherProtocol[9], brokenHeader[0] = 17, 0x4f
	for name, broken := range map[string][]byte{
		"empty": nil, "cut short": answer[:22], "other protocol": otherProtocol, "long header": brokenHeader[:40],
	} {
		if got, isAnswer := parsePingAnswer(broken); isAnswer {
			test.Errorf("%s: the answer is %+v", name, got)
		}
	}
	if _, err := pingPacket(Ping{Address: netip.MustParseAddr("2606:4700::1111")}); err == nil {
		test.Error("a ping to an IPv6 address was made")
	}
}

func TestProviderSpecs(test *testing.T) {
	if best, err := providerSpecFor(nil); err != nil || !best.BestAvailable || best.LocationId != nil {
		test.Errorf("the best available is %+v, %v", best, err)
	}
	const germany = "0190a1b2-0000-7000-8000-000000000003"
	if spec, err := providerSpecFor(&api.Location{ID: germany}); err != nil || spec.BestAvailable || spec.LocationId.String() != germany {
		test.Errorf("Germany is %+v, %v", spec, err)
	}
	if spec, err := providerSpecFor(&api.Location{ID: "nonsense"}); err == nil {
		test.Errorf("nonsense became %+v", spec)
	}
}
