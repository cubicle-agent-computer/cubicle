package main

import (
	"bufio"
	"net"
	"strings"
	"testing"
)

// Review T4: read_file over a body cut short must fail, not return four bytes as the file.
func TestShortBodyIsAnError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for line, err := r.ReadString('\n'); err == nil && line != "\r\n"; line, err = r.ReadString('\n') {
		}
		c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 20\r\n\r\nabcd"))
	}()
	old := base
	base = "http://" + ln.Addr().String()
	defer func() { base = old }()
	out, err := api("GET", "/sandboxes/x/files?path=/f", nil, 200)
	if err == nil || !strings.Contains(err.Error(), "reading response") {
		t.Fatalf("got %q, %v", out, err)
	}
}
