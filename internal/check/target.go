package check

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/synmux/ur/internal/fetch"
	"github.com/synmux/ur/internal/websites"
)

// Kind is what counts as an answer from a target.
type Kind string

// The kinds of targets. Their text is for other programs too.
const (
	// Web asks for a page, and wants a good one.
	Web Kind = "http"
	// TCP only connects.
	TCP Kind = "tcp"
)

// Target is something to check.
type Target struct {
	kind Kind
	// page is only for Web.
	page *url.URL
	// address is a host and port, only for TCP.
	address string
	host    string
	port    uint16
}

// ParsePage reads the address of a web page, the way that people type it.
func ParsePage(typed string) (Target, error) {
	page, err := fetch.ParseAddress(typed)
	var unsupported *fetch.UnsupportedSchemeError
	if errors.As(err, &unsupported) {
		return Target{}, fmt.Errorf(
			"ur can't check %s: addresses, only https:// and http:// ones. "+
				"To see whether something else can be reached, use --tcp with a host and a port, such as example.com:5432",
			unsupported.Scheme,
		)
	}
	if err != nil {
		return Target{}, err
	}
	return Target{kind: Web, page: page, host: page.Hostname()}, nil
}

// ParseTCP reads a host and a port, such as "example.com:5432".
func ParseTCP(typed string) (Target, error) {
	typed = strings.TrimSpace(typed)
	if host, port, err := net.SplitHostPort(typed); err != nil || host == "" || port == "" || strings.Contains(typed, "/") {
		return Target{}, errors.New("--tcp needs a host and a port, such as `ur check --tcp example.com:5432`")
	}
	host, port, err := websites.CheckAddress(typed)
	if err != nil {
		return Target{}, err
	}
	return Target{kind: TCP, address: typed, host: host, port: port}, nil
}

// Kind returns what counts as an answer.
func (target Target) Kind() Kind { return target.kind }

// Host returns the name or the IP address of the target.
func (target Target) Host() string { return target.host }

// String returns the whole address, without a password that is in it.
func (target Target) String() string {
	if target.kind == Web {
		return target.page.Redacted()
	}
	return target.address
}
