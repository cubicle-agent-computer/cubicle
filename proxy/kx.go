package main

import (
	"fmt"
	"io"
	"sync"
)

// Key exchange of a tunnelled TLS connection, read from the server's first bytes (the
// ServerHello is plaintext). The proxy never decrypts a tunnel; it only reads this header.

var groupNames = map[uint16]string{
	0x0017: "P-256", 0x0018: "P-384", 0x0019: "P-521", 0x001d: "X25519", 0x001e: "X448",
	0x11eb: "SecP256r1MLKEM768", 0x11ec: "X25519MLKEM768", 0x11ed: "SecP384r1MLKEM1024",
	0x6399: "X25519Kyber768Draft00",
}

// headRecorder keeps the first max bytes read through it.
type headRecorder struct {
	r   io.Reader
	max int
	mu  sync.Mutex
	buf []byte
}

func (h *headRecorder) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.mu.Lock()
	if room := h.max - len(h.buf); room > 0 && n > 0 {
		h.buf = append(h.buf, p[:min(n, room)]...)
	}
	h.mu.Unlock()
	return n, err
}

func (h *headRecorder) head() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.buf
}

// serverKX describes the server's first TLS flight: "TLS1.3 X25519MLKEM768", "TLS1.2"
// (no hybrid key exchange exists before 1.3), or "not TLS".
func serverKX(b []byte) string {
	// record: type(1)=22 handshake, version(2), length(2); handshake: type(1)=2 ServerHello, length(3)
	if len(b) < 9 || b[0] != 22 || b[5] != 2 {
		return "not TLS"
	}
	p := b[9:]
	// legacy_version(2) random(32) session_id(1+n) cipher(2) compression(1) extensions(2+n)
	if len(p) < 35 {
		return "TLS (truncated)"
	}
	p = p[34:]
	sid := int(p[0])
	if len(p) < 1+sid+3+2 {
		return "TLS (truncated)"
	}
	p = p[1+sid+3:]
	extLen := int(p[0])<<8 | int(p[1])
	p = p[2:]
	if len(p) < extLen {
		return "TLS (truncated)"
	}
	p = p[:extLen]
	tls13, group, haveGroup := false, uint16(0), false
	for len(p) >= 4 {
		typ, l := uint16(p[0])<<8|uint16(p[1]), int(p[2])<<8|int(p[3])
		if len(p) < 4+l {
			break
		}
		body := p[4 : 4+l]
		switch typ {
		case 0x002b: // supported_versions
			if l == 2 && body[0] == 3 && body[1] == 4 {
				tls13 = true
			}
		case 0x0033: // key_share: selected group first (also in a HelloRetryRequest)
			if l >= 2 {
				group, haveGroup = uint16(body[0])<<8|uint16(body[1]), true
			}
		}
		p = p[4+l:]
	}
	if !tls13 {
		return "TLS1.2"
	}
	if !haveGroup {
		return "TLS1.3"
	}
	if n, ok := groupNames[group]; ok {
		return "TLS1.3 " + n
	}
	return fmt.Sprintf("TLS1.3 0x%04x", group)
}
