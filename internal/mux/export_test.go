package mux

import "time"

// Relay is for a test that needs a website with full buffers.
var Relay = relay

// SetLongestGoodbye changes how long a program can still send after the website
// has finished, and returns a function that changes it back.
func SetLongestGoodbye(limit time.Duration) (restore func()) {
	before := longestGoodbye
	longestGoodbye = limit
	return func() { longestGoodbye = before }
}

// SetLongestSilence changes how long a website can say nothing to a program that has
// finished, and returns a function that changes it back.
func SetLongestSilence(limit time.Duration) (restore func()) {
	before := longestSilence
	longestSilence = limit
	return func() { longestSilence = before }
}

// ExplainPort is for a test that may run as an administrator.
var ExplainPort = explainPort
