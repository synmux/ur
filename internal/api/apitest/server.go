// Package apitest is a stand-in for the URnetwork API, for tests only. It keeps
// proxies and devices in memory and answers in the shapes that the real API uses.
package apitest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/synmux/ur/internal/api"
	"github.com/synmux/ur/internal/text"
)

// The API's paths, for naming the route that a Fault applies to.
const (
	PathCodeLogin   = "/auth/code-login"
	PathRenew       = "/auth/network-refresh"
	PathCountries   = "/network/provider-locations"
	PathSearch      = "/network/find-provider-locations"
	PathCreateProxy = "/network/auth-client"
	PathListProxies = "/network/proxies"
	PathRemoveProxy = "/network/remove-client"
	PathBalance     = "/subscription/balance"

	PathEpochs          = "/account/epochs"
	PathWallets         = "/sn/wallet"
	PathLedger          = "/sn/ledger/account"
	PathDevices         = "/network/clients"
	PathSharingDays     = "/stats/providers"
	PathSharingStatuses = "/network/provider-status"

	// URnetwork treats a proxy as a kind of device.
	PathCreateDevice = PathCreateProxy
	PathRemoveDevice = PathRemoveProxy
)

const (
	proxyHost  = "connect.proxy.example"
	httpsPort  = 8443
	socksPort  = 1080
	networkFor = "example-network"

	// How long an idempotency key may be.
	shortestKey = 16
	longestKey  = 255
)

// What URnetwork says about the hosted proxies in an account's plan. It can add
// others.
const (
	HostedProxiesIncluded = "included"
	HostedProxiesNeedPro  = "pro_required"
	HostedProxiesGrace    = "grace"
)

// Fault makes the server fail a request on purpose.
type Fault struct {
	// Status, Body and Header are what to answer with.
	Status int
	Body   string
	Header http.Header
	// Drop closes the connection instead of answering.
	Drop bool
	// Refusal answers with a refusal instead, with the name of the rule behind it.
	Refusal string
	Reason  string
	// RetryAfter is how many seconds the answer says to wait: in the refusal, or
	// in the header Retry-After of any other answer.
	RetryAfter float64
	// AfterActing handles the request before failing, as when an answer is lost
	// on its way back.
	AfterActing bool
}

// Request is a request that the server received.
type Request struct {
	Method string
	Path   string
	Header http.Header
	Body   string
}

// Device is a device that ur added to the account, or a part of one.
type Device struct {
	ClientID string
	Name     string
	// ParentID is the device that this one is a part of.
	ParentID string
	// Secret is what the device connects with.
	Secret string
	Added  time.Time
}

// keptAnswer is the answer to the first request with an idempotency key.
type keptAnswer struct {
	request string
	answer  json.RawMessage
}

// Server is a running stand-in.
type Server struct {
	URL string

	mutex     sync.Mutex
	tokens    map[string]bool
	authCodes map[string]string
	redeemed  map[string]string
	renewals  map[string]string
	places    []api.Location
	proxies   []api.ProxyRecord
	devices   []Device
	removed   map[string]bool
	kept      map[string]keptAnswer
	refusals  map[string]string
	faults    map[string][]Fault
	before    map[string]func()
	after     map[string]func()
	requests  []Request
	noSOCKS   bool
	hosted    string
	balance   map[string]any
	fixed     map[string]string
}

// NewServer starts a stand-in that has a few real places, and no proxies or devices.
// It stops when the test ends.
func NewServer(test testing.TB) *Server {
	test.Helper()
	server := &Server{
		tokens:    map[string]bool{},
		authCodes: map[string]string{},
		redeemed:  map[string]string{},
		renewals:  map[string]string{},
		places:    Places(),
		removed:   map[string]bool{},
		kept:      map[string]keptAnswer{},
		refusals:  map[string]string{},
		faults:    map[string][]Fault{},
		before:    map[string]func(){},
		after:     map[string]func(){},
		fixed:     map[string]string{},
		hosted:    HostedProxiesIncluded,
	}
	listener := httptest.NewServer(http.HandlerFunc(server.serve))
	test.Cleanup(listener.Close)
	server.URL = listener.URL
	return server
}

// Token makes a sign-in token in the real format, with a signature that means
// nothing.
func Token(expires time.Time) string { return TokenFor(networkFor, expires) }

// TokenFor makes a sign-in token for an account with the given name.
func TokenFor(networkName string, expires time.Time) string {
	encode := func(value any) string {
		contents, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		return base64.RawURLEncoding.EncodeToString(contents)
	}
	header := encode(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims := encode(map[string]any{
		"network_name": networkName, "network_id": NetworkID(networkName), "exp": expires.Unix(), "jti": uuid.NewString(),
	})
	return header + "." + claims + "." + base64.RawURLEncoding.EncodeToString([]byte("signature"))
}

// NetworkID is the ID of the account with the given name.
func NetworkID(networkName string) string {
	const customVersion = 8 // for IDs that are made in a way of one's own
	return uuid.NewHash(sha256.New(), uuid.NameSpaceOID, []byte(networkName), customVersion).String()
}

// Accept makes the server accept a token or API key.
func (server *Server) Accept(token string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.tokens[token] = true
}

// AddAuthCode makes an auth code that signs in with the token.
func (server *Server) AddAuthCode(code, token string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.authCodes[code] = token
	server.tokens[token] = true
}

// RenewWith exchanges one accepted token for another.
func (server *Server) RenewWith(token, renewed string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.tokens[token] = true
	server.tokens[renewed] = true
	server.renewals[token] = renewed
}

// WithoutSOCKS makes the account's plan leave SOCKS out.
func (server *Server) WithoutSOCKS() {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.noSOCKS = true
}

// SetHostedProxies changes what the account's plan says about hosted proxies. With
// HostedProxiesNeedPro, it can't make any, but keeps those that it has.
func (server *Server) SetHostedProxies(status string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.hosted = status
}

// SetBalance gives the account a plan and data, in bytes.
func (server *Server) SetBalance(plan string, total, left, reserved int64) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.balance = map[string]any{
		"plan_label":                    plan,
		"start_balance_byte_count":      total,
		"balance_byte_count":            left,
		"open_transfer_byte_count":      reserved,
		"pending_payout_usd_nano_cents": 0,
		"onboarding_offer":              nil,
	}
}

// SetAnswer makes every GET request to a path answer with this JSON. The path can
// have a query, and then only requests with the same query get the answer.
func (server *Server) SetAnswer(path, body string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.fixed[path] = body
}

// Refuse makes every request to a path answer with a refusal message.
func (server *Server) Refuse(path, message string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.refusals[path] = message
}

// Fail queues faults for the next requests to a path.
func (server *Server) Fail(path string, faults ...Fault) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.faults[path] = append(server.faults[path], faults...)
}

// StillRunning makes the next requests to a path answer that an earlier one with
// the same idempotency key is still running. The answer says how many seconds to
// wait, unless that is 0.
func (server *Server) StillRunning(path string, times int, retryAfter float64) {
	server.Fail(path, slices.Repeat([]Fault{{
		Status: http.StatusConflict, RetryAfter: retryAfter,
		Body: `{"error":"A request with this idempotency key is still running.","code":"idempotency_in_progress"}`,
	}}, times)...)
}

// Before runs a function whenever a request to a path arrives.
func (server *Server) Before(path string, action func()) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.before[path] = action
}

// After runs a function whenever the answer to a request to a path is ready, and
// sends the answer when that returns.
func (server *Server) After(path string, action func()) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.after[path] = action
}

// AddProxy adds a proxy as another app would have made it.
func (server *Server) AddProxy(name, note string, created time.Time) api.ProxyRecord {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	return server.addProxy(name, note, created)
}

// Proxies returns the proxies that exist now.
func (server *Server) Proxies() []api.ProxyRecord {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	return append([]api.ProxyRecord(nil), server.proxies...)
}

// Devices returns the devices that ur added and that exist now, with their parts.
func (server *Server) Devices() []Device {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	return append([]Device(nil), server.devices...)
}

// RemoveDevice removes a device with its parts, as another app would.
func (server *Server) RemoveDevice(clientID string) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	server.removeDevice(clientID)
}

// Requests returns the requests to a path, in order.
func (server *Server) Requests(path string) []Request {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	var matching []Request
	for _, received := range server.requests {
		if received.Path == path {
			matching = append(matching, received)
		}
	}
	return matching
}

func (server *Server) addProxy(name, note string, created time.Time) api.ProxyRecord {
	token := "Token" + strings.ReplaceAll(uuid.NewString(), "-", "")
	record := api.ProxyRecord{
		ClientID:    uuid.NewString(),
		Description: name,
		DeviceName:  name,
		Note:        note,
		CreateTime:  created,
		Access: &api.ProxyAccess{
			Token:    token,
			HTTPSURL: fmt.Sprintf("https://%s.%s:%d", strings.ToLower(token), proxyHost, httpsPort),
			SOCKSURL: fmt.Sprintf("socks5h://%s:%d", proxyHost, socksPort),
		},
	}
	if server.noSOCKS {
		record.Access.SOCKSURL = ""
	}
	server.proxies = append(server.proxies, record)
	return record
}

func (server *Server) serve(response http.ResponseWriter, request *http.Request) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	if action := server.before[request.URL.Path]; action != nil {
		server.withoutLock(action)
	}

	var body json.RawMessage
	if request.ContentLength != 0 {
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			http.Error(response, "Bad request.", http.StatusBadRequest)
			return
		}
	}
	path := request.URL.Path
	server.requests = append(server.requests, Request{
		Method: request.Method, Path: path, Header: request.Header.Clone(), Body: string(body),
	})
	if queued := server.faults[path]; len(queued) > 0 {
		server.faults[path] = queued[1:]
		if queued[0].AfterActing {
			server.route(httptest.NewRecorder(), request, body)
		}
		fail(response, queued[0])
		return
	}
	delayed := server.after[path]
	if delayed == nil {
		server.route(response, request, body)
		return
	}
	ready := httptest.NewRecorder()
	server.route(ready, request, body)
	server.withoutLock(delayed)
	maps.Copy(response.Header(), ready.Header())
	response.WriteHeader(ready.Code)
	_, _ = response.Write(ready.Body.Bytes())
}

// withoutLock calls a function that can call the server's methods. It takes the
// lock again even when the function panics.
func (server *Server) withoutLock(action func()) {
	server.mutex.Unlock()
	defer server.mutex.Lock()
	action()
}

func fail(response http.ResponseWriter, fault Fault) {
	if fault.Drop {
		connection, _, err := http.NewResponseController(response).Hijack()
		if err != nil {
			panic(err)
		}
		_ = connection.Close()
		return
	}
	if fault.Refusal != "" {
		refusal := map[string]any{"message": fault.Refusal, "retry_after_seconds": fault.RetryAfter}
		if fault.Reason != "" {
			refusal["reason"] = fault.Reason
		}
		answer(response, map[string]any{"error": refusal})
		return
	}
	if fault.RetryAfter > 0 {
		response.Header().Set("Retry-After", strconv.FormatFloat(fault.RetryAfter, 'f', -1, 64))
	}
	for name, values := range fault.Header {
		response.Header()[name] = values
	}
	http.Error(response, fault.Body, fault.Status)
}

func (server *Server) route(response http.ResponseWriter, request *http.Request, body json.RawMessage) {
	token := strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
	path := request.URL.Path
	switch path {
	case PathCodeLogin, PathCountries, PathSearch:
	default:
		if !server.tokens[token] {
			http.Error(response, "Not authorized.", http.StatusUnauthorized)
			return
		}
	}
	if message, refused := server.refusals[path]; refused {
		answer(response, map[string]any{"error": map[string]any{"message": message, "client_limit_exceeded": true}})
		return
	}
	switch request.Method + " " + path {
	case "POST " + PathCodeLogin:
		server.codeLogin(response, body)
	case "POST " + PathRenew:
		if renewed, found := server.renewals[token]; found {
			answer(response, map[string]string{"by_jwt": renewed})
			return
		}
		refuse(response, "This token can't be renewed.")
	case "GET " + PathCountries:
		answer(response, map[string]any{"locations": server.places})
	case "POST " + PathSearch:
		server.search(response, body)
	case "GET " + PathListProxies:
		answer(response, map[string]any{"clients": server.proxies, "plan": map[string]any{
			"pro": !server.noSOCKS, "pro_features_enforced": server.noSOCKS, "hosted_proxies": server.hosted,
		}})
	case "GET " + PathBalance:
		answer(response, server.balance)
	case "POST " + PathCreateProxy:
		server.create(response, request, body)
	case "POST " + PathRemoveProxy:
		server.remove(response, body)
	default:
		body, found := server.fixed[request.URL.RequestURI()]
		if !found {
			body, found = server.fixed[path]
		}
		if !found && path == PathDevices {
			body, found = server.listDevices(), true
		}
		if !found || request.Method != http.MethodGet {
			http.NotFound(response, request)
			return
		}
		answer(response, json.RawMessage(body))
	}
}

func (server *Server) codeLogin(response http.ResponseWriter, body json.RawMessage) {
	var arguments struct {
		AuthCode  string `json:"auth_code"`
		RequestID string `json:"request_id"`
	}
	decode(body, &arguments)
	if token, found := server.redeemed[arguments.RequestID]; found && arguments.RequestID != "" {
		answer(response, map[string]string{"by_jwt": token})
		return
	}
	token, found := server.authCodes[arguments.AuthCode]
	if !found {
		refuse(response, "This auth code is incomplete. Copy the whole code and try again.")
		return
	}
	delete(server.authCodes, arguments.AuthCode)
	server.redeemed[arguments.RequestID] = token
	answer(response, map[string]string{"by_jwt": token})
}

// search finds places by any part of their name or surroundings. Like the real
// search, it gives a distance to places that are only close.
func (server *Server) search(response http.ResponseWriter, body json.RawMessage) {
	var arguments struct {
		Query string `json:"query"`
	}
	decode(body, &arguments)
	query := text.Fold(arguments.Query)
	var found []api.Location
	for _, place := range server.places {
		surroundings := text.Fold(strings.Join([]string{place.Name, place.Region, place.Country}, "|"))
		switch {
		case strings.Contains(surroundings, query):
			found = append(found, place)
		case len(query) > 4 && strings.Contains(surroundings, query[:4]):
			place.MatchDistance = 1
			found = append(found, place)
		}
	}
	answer(response, map[string]any{"locations": found})
}

// create makes a proxy or a device. A request with the same key as an earlier one
// gets its answer. As in the real API, a request without a key just runs, and then
// so does every repeat of it.
func (server *Server) create(response http.ResponseWriter, request *http.Request, body json.RawMessage) {
	key := request.Header.Get("Idempotency-Key")
	kept, isRepeat := server.kept[key]
	switch {
	case request.Header.Values("Idempotency-Key") != nil && !isIdempotencyKey(key):
		refuseKey(response, http.StatusBadRequest, "idempotency_key_invalid", "The idempotency key is malformed.")
		return
	case isRepeat && kept.request != string(body):
		refuseKey(response, http.StatusUnprocessableEntity, "idempotency_key_reused",
			"The idempotency key was sent before with a different request.")
		return
	case isRepeat:
		answer(response, kept.answer)
		return
	}
	var arguments struct {
		ProxyConfig json.RawMessage `json:"proxy_config"`
	}
	decode(body, &arguments)
	if arguments.ProxyConfig == nil {
		server.createDevice(response, key, body)
		return
	}
	server.createProxy(response, key, body)
}

// isIdempotencyKey reports whether the real API takes a key: 16 to 255 printable
// ASCII characters.
func isIdempotencyKey(key string) bool {
	return len(key) >= shortestKey && len(key) <= longestKey &&
		!strings.ContainsFunc(key, func(character rune) bool { return character < '!' || character > '~' })
}

// refuseKey answers as the real API does when something is wrong with a key, which
// is unlike any other refusal.
func refuseKey(response http.ResponseWriter, status int, code, message string) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	_, _ = response.Write(encode(map[string]string{"error": message, "code": code}))
}

// keep remembers the answer to a request that has a key.
func (server *Server) keep(key string, body, created json.RawMessage) {
	if key != "" {
		server.kept[key] = keptAnswer{request: string(body), answer: created}
	}
}

func (server *Server) createDevice(response http.ResponseWriter, key string, body json.RawMessage) {
	var arguments struct {
		Description string `json:"description"`
		DeviceSpec  string `json:"device_spec"`
		ParentID    string `json:"source_client_id"`
	}
	decode(body, &arguments)
	if arguments.DeviceSpec == "" {
		http.Error(response, "Internal server error.", http.StatusInternalServerError)
		return
	}
	if arguments.ParentID != "" && !slices.ContainsFunc(server.devices, func(device Device) bool { return device.ClientID == arguments.ParentID }) {
		refuse(response, "Client does not exist.")
		return
	}
	device := Device{
		ClientID: uuid.NewString(), Name: arguments.Description, ParentID: arguments.ParentID, Secret: uuid.NewString(), Added: time.Now(),
	}
	server.devices = append(server.devices, device)
	created := encode(map[string]string{"client_id": device.ClientID, "by_client_jwt": device.Secret})
	server.keep(key, body, created)
	answer(response, created)
}

// listDevices answers with the devices, but not with their parts.
func (server *Server) listDevices() string {
	listed := []map[string]any{}
	for _, device := range server.devices {
		if device.ParentID == "" {
			listed = append(listed, map[string]any{
				"client_id": device.ClientID, "device_id": uuid.NewString(), "device_name": device.Name, "description": device.Name,
				"create_time": device.Added, "auth_time": device.Added, "connections": nil,
			})
		}
	}
	return string(encode(map[string]any{"clients": listed}))
}

func (server *Server) createProxy(response http.ResponseWriter, key string, body json.RawMessage) {
	var arguments struct {
		Description string `json:"description"`
		DeviceSpec  string `json:"device_spec"`
		Principal   string `json:"principal"`
		ProxyConfig struct {
			InitialDeviceState struct {
				Location struct {
					ConnectLocationID struct {
						LocationID    string `json:"location_id"`
						BestAvailable bool   `json:"best_available"`
					} `json:"connect_location_id"`
				} `json:"location"`
			} `json:"initial_device_state"`
			ExitClass string `json:"exit_class"`
		} `json:"proxy_config"`
	}
	decode(body, &arguments)
	if server.hosted == HostedProxiesNeedPro {
		answer(response, map[string]any{"error": map[string]any{
			"message": "Hosted proxies, including the browser extension, are part of Pro. Get Pro at ur.io.",
			"reason":  "proxy_pro_required", "upgrade_required": true, "client_limit_exceeded": false,
		}})
		return
	}
	wanted := arguments.ProxyConfig.InitialDeviceState.Location.ConnectLocationID
	if !wanted.BestAvailable && !server.hasPlace(wanted.LocationID) {
		refuse(response, "Invalid location")
		return
	}
	// The real API doesn't say afterwards that a proxy has an exit class.
	if class := arguments.ProxyConfig.ExitClass; class != "" && class != "residential" {
		refuse(response, `exit_class must be "residential".`)
		return
	}
	if len(arguments.Principal) > api.MaximumProxyNoteLength {
		refuse(response, fmt.Sprintf("Principal too long (limit %d).", api.MaximumProxyNoteLength))
		return
	}
	// The real database rejects other text that is too long, which ends as a 500.
	if len([]rune(arguments.Description)) > api.MaximumProxyNameLength || arguments.DeviceSpec == "" {
		http.Error(response, "Internal server error.", http.StatusInternalServerError)
		return
	}
	record := server.addProxy(arguments.Description, arguments.Principal, time.Now())
	created := encode(map[string]any{
		"client_id":           record.ClientID,
		"by_client_jwt":       "unused",
		"proxy_config_result": record.Access,
	})
	server.keep(key, body, created)
	answer(response, created)
}

func (server *Server) hasPlace(identifier string) bool {
	for _, place := range server.places {
		if place.ID == identifier {
			return true
		}
	}
	return false
}

func (server *Server) removeDevice(clientID string) {
	if clientID == "" {
		return // it is the parent of every device that isn't part of another one
	}
	server.devices = slices.DeleteFunc(server.devices, func(device Device) bool {
		if device.ClientID != clientID && device.ParentID != clientID {
			return false
		}
		server.removed[device.ClientID] = true
		return true
	})
}

func (server *Server) remove(response http.ResponseWriter, body json.RawMessage) {
	var arguments struct {
		ClientID string `json:"client_id"`
	}
	decode(body, &arguments)
	for index, record := range server.proxies {
		if record.ClientID == arguments.ClientID {
			server.proxies = append(server.proxies[:index:index], server.proxies[index+1:]...)
			server.removed[record.ClientID] = true
		}
	}
	server.removeDevice(arguments.ClientID)
	// The real API keeps a removed proxy for a while, and removing it again
	// succeeds.
	if server.removed[arguments.ClientID] {
		answer(response, struct{}{})
		return
	}
	refuse(response, "Client does not exist.")
}

func decode(body json.RawMessage, arguments any) {
	if err := json.Unmarshal(body, arguments); err != nil {
		panic(err)
	}
}

func encode(value any) json.RawMessage {
	contents, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return contents
}

func answer(response http.ResponseWriter, value any) {
	response.Header().Set("Content-Type", "application/json")
	_, _ = response.Write(encode(value))
}

func refuse(response http.ResponseWriter, message string) {
	answer(response, map[string]any{"error": map[string]string{"message": message}})
}
