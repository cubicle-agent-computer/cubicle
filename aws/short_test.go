package aws

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
)

// shortServer answers every request with a 200 whose body is shorter than its
// Content-Length, then closes the connection.
func shortServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for line, err := r.ReadString('\n'); err == nil && line != "\r\n"; line, err = r.ReadString('\n') {
				}
				c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 20\r\n\r\nabcd"))
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// Review T4: a body cut short must be an error, not four bytes of object.
func TestShortBodyIsAnError(t *testing.T) {
	url := shortServer(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKID")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	c := &Config{Region: "us-east-1", Endpoint: url}
	b, err := c.GetObject(context.Background(), "bucket", "key")
	if err == nil || !strings.Contains(err.Error(), "reading response") {
		t.Fatalf("GetObject: %q, %v", b, err)
	}
	_, err = (&Config{Region: "us-east-1", Endpoint: url}).assumeRoleWithWebIdentity(context.Background(), "arn:aws:iam::1:role/r", "tok")
	if err == nil || !strings.Contains(err.Error(), "reading response") {
		t.Fatalf("sts: %v", err)
	}
}
