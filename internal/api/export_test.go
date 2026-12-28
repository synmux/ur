package api

import "time"

// SetAttemptTimeout changes how long one try may take, so that a test doesn't
// have to wait for it.
func (client *Client) SetAttemptTimeout(limit time.Duration) {
	if client.httpClient.Timeout == 0 {
		panic("a try has no time limit") // and the test would hide that
	}
	client.httpClient.Timeout = limit
}

// SetOperationTimeout changes how long all tries together may take.
func (client *Client) SetOperationTimeout(limit time.Duration) { client.operationTimeout = limit }

// SetMaximumResponseBytes changes how long an answer may be.
func (client *Client) SetMaximumResponseBytes(limit int64) { client.maximumResponseBytes = limit }
