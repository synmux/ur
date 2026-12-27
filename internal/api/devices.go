package api

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// Device is a device that is signed in to the account, whether or not it shares
// its connection. Hosted proxies aren't among them.
type Device struct {
	ClientID string `json:"client_id"`
	// DeviceID is another ID, which URnetwork gives the device apart from the
	// sign-in of its app.
	DeviceID    string `json:"device_id"`
	Name        string `json:"device_name"`
	Description string `json:"description"`
	// System is what the app says that it runs on, such as "26.1.0 MacBook Pro" or
	// "linux arm64". Some apps don't say.
	System    string    `json:"device_spec"`
	AddedTime time.Time `json:"create_time"`
	// SeenTime is when the device last connected or signed in, to the hour. While
	// it stays connected, this doesn't change.
	SeenTime time.Time `json:"auth_time"`
	// Label and Roles are for programs that manage devices. URnetwork calls the
	// label the principal.
	Label string   `json:"principal"`
	Roles []string `json:"roles"`
	// ProvideMode is provideModePublic, or 0 when the device doesn't share with
	// everyone.
	ProvideMode int `json:"provide_mode"`
	// Exit is where the device comes out when it has an exit that nobody else uses.
	Exit *ProxyExit `json:"exit"`
	// Connections holds only those that are open now.
	Connections []DeviceConnection `json:"connections"`
}

// DeviceConnection is an open connection from a device to URnetwork. A device can
// have several.
type DeviceConnection struct {
	OpenedTime time.Time `json:"connect_time"`
	// Host, Service and Block say which of URnetwork's servers it goes to.
	Host    string `json:"connection_host"`
	Service string `json:"connection_service"`
	Block   string `json:"connection_block"`
}

// provideModePublic is the mode of a device that shares its connection with
// everyone.
const provideModePublic = 3

// SharesWithEveryone reports whether the device is set to share its connection
// with other people.
func (device Device) SharesWithEveryone() bool { return device.ProvideMode == provideModePublic }

// OnlineSince returns when the oldest of the open connections began, or the zero
// time for a device that isn't connected.
func (device Device) OnlineSince() time.Time {
	if len(device.Connections) == 0 {
		return time.Time{}
	}
	return slices.MinFunc(device.Connections, func(one, other DeviceConnection) int {
		return one.OpenedTime.Compare(other.OpenedTime)
	}).OpenedTime
}

// Devices returns the account's devices.
func (client *Client) Devices(ctx context.Context) ([]Device, error) {
	var answer struct {
		Devices []Device `json:"clients"`
	}
	err := client.do(ctx, call{method: http.MethodGet, path: "/network/clients", repeatable: true}, &answer)
	return answer.Devices, err
}
