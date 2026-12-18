package mcp

import (
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

// A client that sends part of a request header and then stalls must not
// hold the connection open forever. (Why)
func TestRuntimeClosesStalledHeader(t *testing.T) {
	prev := mcpReadHeaderTimeout
	mcpReadHeaderTimeout = 200 * time.Millisecond
	t.Cleanup(func() { mcpReadHeaderTimeout = prev })

	r, _ := newTestRuntime(t)
	r.bind(0)
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", r.GetStatus().Port))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("POST /mcp HTTP/1.1\r\nHost: 127.0.0.1\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	_, err = io.ReadAll(conn)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("server kept the stalled connection open")
	}
	if waited := time.Since(start); waited > 3*time.Second {
		t.Fatalf("server closed the stalled connection after %v", waited)
	}
}
