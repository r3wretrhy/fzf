package fzf

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// writeChunks writes each chunk on its own, and net.Pipe delivers them as
// separate reads. closeAfter is false when the client keeps the connection
// open, which is what HTTP/1.1 does after a request.
func writeChunks(conn net.Conn, chunks []string, closeAfter bool) {
	for _, chunk := range chunks {
		if _, err := conn.Write([]byte(chunk)); err != nil {
			return
		}
	}
	if closeAfter {
		conn.Close()
	}
}

func splitChunks(s string, n int) []string {
	chunks := []string{}
	for len(s) > 0 {
		if n > len(s) {
			n = len(s)
		}
		chunks = append(chunks, s[:n])
		s = s[n:]
	}
	return chunks
}

func serveListen(t *testing.T, hs httpServer, raw string, chunk int, closeAfter bool) (string, []*action) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})
	client.SetDeadline(time.Now().Add(3 * time.Second))

	actions := make(chan []*action, 1)
	if hs.actionChannel == nil {
		hs.actionChannel = actions
	}
	if hs.getHandler == nil {
		hs.getHandler = func(p getParams) string {
			return fmt.Sprintf(`{"limit":%d,"offset":%d}`, p.limit, p.offset)
		}
	}

	got := make(chan string, 1)
	go func() {
		got <- hs.handleHttpRequest(server)
	}()
	go writeChunks(client, splitChunks(raw, chunk), closeAfter)

	select {
	case resp := <-got:
		var posted []*action
		select {
		case posted = <-hs.actionChannel:
		default:
		}
		return resp, posted
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the listener to answer")
	}
	return "", nil
}

func TestListenSplitGet(t *testing.T) {
	raw := "GET /?limit=2&offset=1 HTTP/1.1\r\nX-API-Key: secret\r\nHost: localhost\r\n\r\n"
	resp, _ := serveListen(t, httpServer{apiKey: []byte("secret")}, raw, 1, false)
	if !strings.Contains(resp, "200") || !strings.Contains(resp, `"limit":2`) || !strings.Contains(resp, `"offset":1`) {
		t.Fatalf("response: %q", resp)
	}
}

func TestListenSplitPost(t *testing.T) {
	body := "change-query(hello)"
	raw := fmt.Sprintf("POST / HTTP/1.1\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	resp, actions := serveListen(t, httpServer{}, raw, 1, false)
	if !strings.Contains(resp, "200") {
		t.Fatalf("response: %q", resp)
	}
	if len(actions) != 1 || actions[0].t != actChangeQuery || actions[0].a != "hello" {
		t.Fatalf("actions: %+v", actions)
	}
}

func TestListenPostBodyEndsWithCRLF(t *testing.T) {
	// The body is exactly Content-Length and ends with CRLF. The client
	// keeps the connection open, as HTTP/1.1 does.
	body := "reload(seq 1)\r\n"
	raw := fmt.Sprintf("POST / HTTP/1.1\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	resp, actions := serveListen(t, httpServer{}, raw, 1, false)
	if !strings.Contains(resp, "200") {
		t.Fatalf("response: %q", resp)
	}
	if len(actions) != 1 || actions[0].t != actReload || actions[0].a != "seq 1" {
		t.Fatalf("actions: %+v", actions)
	}
}

func TestListenLongLine(t *testing.T) {
	// Longer than bufio.Scanner's default 64KB token, still under the 1MB cap.
	body := "change-query(" + strings.Repeat("a", 70*1024) + ")"
	raw := fmt.Sprintf("POST / HTTP/1.1\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	resp, actions := serveListen(t, httpServer{}, raw, 32*1024, false)
	if !strings.Contains(resp, "200") {
		t.Fatalf("response: %q", resp)
	}
	if len(actions) != 1 || actions[0].t != actChangeQuery || actions[0].a != strings.Repeat("a", 70*1024) {
		t.Fatalf("action len=%d type=%v", len(actions), actions)
	}
}

func TestListenRejectsBadKeyAndMissingLength(t *testing.T) {
	raw := "GET / HTTP/1.1\r\nX-API-Key: no\r\n\r\n"
	resp, _ := serveListen(t, httpServer{apiKey: []byte("secret")}, raw, 3, true)
	if !strings.Contains(resp, "401") {
		t.Fatalf("response: %q", resp)
	}

	raw = "POST / HTTP/1.1\r\n\r\n"
	resp, _ = serveListen(t, httpServer{}, raw, 1, true)
	if !strings.Contains(resp, "400") || !strings.Contains(resp, "content-length") {
		t.Fatalf("response: %q", resp)
	}
}

func TestListenWholeRequest(t *testing.T) {
	body := "up"
	raw := fmt.Sprintf("POST / HTTP/1.1\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	resp, actions := serveListen(t, httpServer{}, raw, len(raw), true)
	if !strings.Contains(resp, "200") {
		t.Fatalf("response: %q", resp)
	}
	if len(actions) != 1 || actions[0].t != actUp {
		t.Fatalf("actions: %+v", actions)
	}
}
