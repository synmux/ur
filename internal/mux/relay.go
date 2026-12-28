package mux

import (
	"context"
	"io"
	"net"
	"time"
)

// relayBufferBytes is for each direction of a connection. Many connections do nothing
// for most of the time, and still have both.
const relayBufferBytes = 16 << 10

// longestGoodbye is how long a program can still send after the website has
// finished. It is a variable so that a test doesn't have to wait.
var longestGoodbye = 30 * time.Second

// longestSilence is how long a website can say nothing to a program that has finished
// sending. Most such programs have gone, which looks the same from here. It is a
// variable for the same reason.
var longestSilence = 5 * time.Minute

// clientConnection is a program's connection to this proxy. Some of what the
// program sent can be in the reader already.
type clientConnection struct {
	net.Conn
	reader io.Reader
}

func (client *clientConnection) Read(buffer []byte) (int, error) { return client.reader.Read(buffer) }

// NetConn returns the connection inside, as tls.Conn does.
func (client *clientConnection) NetConn() net.Conn { return client.Conn }

// find returns the outermost of a connection and the ones inside it that can do
// something.
func find[Ability any](connection net.Conn) (Ability, bool) {
	for {
		if able, found := connection.(Ability); found {
			return able, true
		}
		wrapper, isWrapper := connection.(interface{ NetConn() net.Conn })
		if !isWrapper {
			var none Ability
			return none, false
		}
		connection = wrapper.NetConn()
	}
}

// closeWrite tells the other side that nothing more comes, if that is possible.
func closeWrite(connection net.Conn) {
	if half, canClose := find[interface{ CloseWrite() error }](connection); canClose {
		_ = half.CloseWrite()
	}
}

// closeAsBroken closes a program's connection in a way that it can't mistake for
// the end of what it was receiving.
func closeAsBroken(connection net.Conn) {
	if lingering, canReset := find[interface{ SetLinger(seconds int) error }](connection); canReset {
		_ = lingering.SetLinger(0)
	}
	_ = connection.Close()
}

// relay copies between a program and a website until both are done or the context
// ends, and closes both.
func relay(ctx context.Context, client, website net.Conn) {
	stop := context.AfterFunc(ctx, func() {
		// Either one can be what the copying waits for.
		_ = client.Close()
		_ = website.Close()
	})
	defer stop()
	sending := make(chan struct{})
	go func() {
		defer close(sending)
		readError, writeError := copyAll(website, client)
		switch {
		case readError != nil:
			_ = website.Close()
		case writeError == nil:
			closeWrite(website)
		}
		// Without a way to the website, the other direction ends soon too.
	}()
	readError, writeError := copyAll(client, website)
	if readError != nil {
		closeAsBroken(client)
	}
	if readError == nil && writeError == nil {
		closeWrite(client)
		goodbye := time.Now().Add(longestGoodbye)
		_ = client.SetReadDeadline(goodbye)
		_ = website.SetWriteDeadline(goodbye) // the website may have stopped reading too
		<-sending
	}
	_ = client.Close()
	_ = website.Close()
	<-sending
}

// copyAll copies until the source ends, and tells the two ways to fail apart.
func copyAll(destination io.Writer, source io.Reader) (readError, writeError error) {
	buffer := make([]byte, relayBufferBytes)
	for {
		count, err := source.Read(buffer)
		if count > 0 {
			if _, writeError := destination.Write(buffer[:count]); writeError != nil {
				return nil, writeError
			}
		}
		if err == io.EOF { //nolint:errorlint // which a Reader never wraps
			return nil, nil
		}
		if err != nil {
			return err, nil
		}
	}
}
