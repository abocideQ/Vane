package router

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func buildTLSClientHello(sni string) []byte {
	var sniExtBody []byte
	if sni != "" {
		name := []byte(sni)
		entry := append([]byte{0x00}, byte(len(name)>>8), byte(len(name)))
		entry = append(entry, name...)
		list := append([]byte{byte(len(entry) >> 8), byte(len(entry))}, entry...)
		sniExtBody = list
	}
	var exts []byte
	if len(sniExtBody) > 0 {
		exts = append(exts, 0x00, 0x00, byte(len(sniExtBody)>>8), byte(len(sniExtBody)))
		exts = append(exts, sniExtBody...)
	}
	var body []byte
	body = append(body, 0x03, 0x03) // version
	body = append(body, make([]byte, 32)...)
	body = append(body, 0x00)                   // session id len
	body = append(body, 0x00, 0x02, 0x13, 0x01) // cipher suites
	body = append(body, 0x01, 0x00)             // compression
	body = append(body, byte(len(exts)>>8), byte(len(exts)))
	body = append(body, exts...)
	hs := []byte{0x01, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	hs = append(hs, body...)
	rec := []byte{0x16, 0x03, 0x01, byte(len(hs) >> 8), byte(len(hs))}
	return append(rec, hs...)
}

func buildTLSServerHello() []byte {
	body := []byte{0x03, 0x03}
	body = append(body, make([]byte, 32)...)
	body = append(body, 0x00)       // session id len
	body = append(body, 0x13, 0x01) // cipher
	body = append(body, 0x00)       // compression
	body = append(body, 0x00, 0x00) // extensions len
	hs := []byte{0x02, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	hs = append(hs, body...)
	rec := []byte{0x16, 0x03, 0x03, byte(len(hs) >> 8), byte(len(hs))}
	return append(rec, hs...)
}

func buildTLSAlert() []byte {
	return []byte{0x15, 0x03, 0x03, 0x00, 0x02, 0x02, 0x28}
}

func TestParseClientHelloSNI(t *testing.T) {
	hello := buildTLSClientHello("www.example.com")
	if got := parseClientHelloSNI(hello); got != "www.example.com" {
		t.Errorf("SNI = %q, want www.example.com", got)
	}
	if got := parseClientHelloSNI([]byte("GET / HTTP/1.1")); got != "" {
		t.Errorf("non-TLS SNI = %q", got)
	}
	if got := parseClientHelloSNI(hello[:20]); got != "" {
		t.Errorf("truncated hello should not panic or return SNI, got %q", got)
	}
	if !looksLikeTLS(hello) || looksLikeTLS([]byte("GET / HTTP/1.1")) {
		t.Errorf("looksLikeTLS misdetected")
	}
}

func TestStartFirstPacketBuffersClientHello(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	hello := buildTLSClientHello("hello.example.com")
	fp := StartFirstPacket(server, 100*time.Millisecond)
	go func() { _, _ = client.Write(hello) }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	data, err := fp.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if !bytes.Equal(data, hello) {
		t.Errorf("buffered first packet mismatch: got %d bytes want %d", len(data), len(hello))
	}
}

func TestStartFirstPacketNoData(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	fp := StartFirstPacket(server, 40*time.Millisecond)
	start := time.Now()
	data, err := fp.Wait(context.Background())
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if len(data) != 0 {
		t.Errorf("expected no data, got %d bytes", len(data))
	}
	if d := time.Since(start); d < 30*time.Millisecond || d > 400*time.Millisecond {
		t.Errorf("unexpected no-data wait: %v", d)
	}
}

func TestValidateServerHello(t *testing.T) {
	sh := buildTLSServerHello()
	alert := buildTLSAlert()

	t.Run("valid ServerHello", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		go func() { _, _ = server.Write(append(append([]byte{}, sh...), []byte("EXTRA")...)) }()
		var pre bytes.Buffer
		ok, hard, reason := validateServerHello(client, &pre, time.Second)
		if !ok || hard {
			t.Fatalf("expected valid ServerHello, ok=%v hard=%v reason=%s", ok, hard, reason)
		}
		if !bytes.Equal(pre.Bytes(), sh) {
			t.Errorf("prefix bytes mismatch")
		}
		extra := make([]byte, 5)
		if _, err := io.ReadFull(client, extra); err != nil || string(extra) != "EXTRA" {
			t.Errorf("remaining bytes should stay in conn: %q %v", extra, err)
		}
		_ = server.Close()
	})
	t.Run("TLS alert is hard failure", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		go func() { _, _ = server.Write(alert); _ = server.Close() }()
		var pre bytes.Buffer
		ok, hard, reason := validateServerHello(client, &pre, time.Second)
		if ok || !hard {
			t.Errorf("alert should be hard failure: ok=%v hard=%v reason=%s", ok, hard, reason)
		}
	})
	t.Run("EOF is hard failure", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		go func() { _ = server.Close() }()
		var pre bytes.Buffer
		ok, hard, _ := validateServerHello(client, &pre, time.Second)
		if ok || !hard {
			t.Errorf("EOF should be hard failure: ok=%v hard=%v", ok, hard)
		}
	})
	t.Run("timeout is soft failure", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		var pre bytes.Buffer
		ok, hard, reason := validateServerHello(client, &pre, 40*time.Millisecond)
		if ok || hard {
			t.Errorf("timeout should be soft failure: ok=%v hard=%v reason=%s", ok, hard, reason)
		}
	})
	t.Run("garbage is hard failure", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		go func() {
			_, _ = server.Write([]byte{0x17, 0x03, 0x03, 0x00, 0x02, 0x01, 0x02})
			_ = server.Close()
		}()
		var pre bytes.Buffer
		ok, hard, _ := validateServerHello(client, &pre, time.Second)
		if ok || !hard {
			t.Errorf("application data should be rejected as hard failure")
		}
	})
}

func TestPrefixedConnReplaysPrefix(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	pc := newPrefixedConn(a, []byte("HELLO"))
	go func() { _, _ = b.Write([]byte("WORLD")) }()
	buf := make([]byte, 10)
	if _, err := io.ReadFull(pc, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "HELLOWORLD" {
		t.Errorf("prefixed conn = %q", buf)
	}
}
