package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

// Exercise http.Server and Shutdown without opening a listening socket.
type pipeListener struct {
	conn   net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *pipeListener) Accept() (net.Conn, error) {
	if c := l.conn; c != nil {
		l.conn = nil
		return c, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}
func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

func TestShutdownDrainsRequest(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	defer server.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	l := &pipeListener{conn: server, closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			return
		case <-release:
			_, _ = io.WriteString(w, "drained")
		}
	})
	done := make(chan error, 1)
	go func() { done <- serve(ctx, l, h) }()
	if _, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case e := <-done:
			t.Fatal("stopped during request", e)
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for server")
		}
	}
	wait(started)
	cancel()
	wait(l.closed)
	close(release)
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || string(body) != "drained" {
		t.Fatal(resp.StatusCode, string(body), err)
	}
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("did not stop")
	}
}

func TestServeFailure(t *testing.T) {
	l := &pipeListener{closed: make(chan struct{})}
	_ = l.Close()
	if err := serve(context.Background(), l, http.NotFoundHandler()); err == nil {
		t.Fatal("missing listener error")
	}
}
