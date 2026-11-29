// Just enough SIP (RFC 3261, UDP on loopback) to serve one GNOME Calls account.
package main

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

type header struct{ name, value string }

type message struct {
	start   string
	headers []header
	body    []byte
}

var compactNames = map[string]string{"v": "via", "f": "from", "t": "to", "i": "call-id", "m": "contact", "l": "content-length", "c": "content-type"}

func canonical(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if full, ok := compactNames[name]; ok {
		return full
	}
	return name
}

func parseMessage(data []byte) (message, error) {
	head, body, ok := strings.Cut(string(data), "\r\n\r\n")
	if !ok {
		return message{}, errors.New("no end of headers")
	}
	lines := strings.Split(head, "\r\n")
	m := message{start: lines[0], body: []byte(body)}
	for _, line := range lines[1:] {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(m.headers) > 0 {
			m.headers[len(m.headers)-1].value += " " + strings.TrimSpace(line)
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return message{}, errors.New("bad header line")
		}
		m.headers = append(m.headers, header{strings.TrimSpace(name), strings.TrimSpace(value)})
	}
	return m, nil
}

func (m message) get(name string) string {
	for _, h := range m.headers {
		if canonical(h.name) == canonical(name) {
			return h.value
		}
	}
	return ""
}

func (m message) isResponse() bool { return strings.HasPrefix(m.start, "SIP/2.0 ") }

func (m message) status() int {
	f := strings.Fields(m.start)
	if !m.isResponse() || len(f) < 2 {
		return 0
	}
	code, _ := strconv.Atoi(f[1])
	return code
}

// request returns the method and request URI.
func (m message) request() (string, string) {
	f := strings.Fields(m.start)
	if m.isResponse() || len(f) != 3 {
		return "", ""
	}
	return f[0], f[1]
}

func (m *message) add(name, value string) { m.headers = append(m.headers, header{name, value}) }

func (m message) bytes() []byte {
	var b strings.Builder
	b.WriteString(m.start + "\r\n")
	for _, h := range m.headers {
		if canonical(h.name) != "content-length" {
			b.WriteString(h.name + ": " + h.value + "\r\n")
		}
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n", len(m.body))
	b.Write(m.body)
	return []byte(b.String())
}

// response builds a reply to req; toTag is added if the To header has none.
func response(req message, code int, reason, toTag string) message {
	r := message{start: fmt.Sprintf("SIP/2.0 %d %s", code, reason)}
	for _, h := range req.headers {
		switch canonical(h.name) {
		case "via", "from", "call-id", "cseq", "record-route":
			r.headers = append(r.headers, h)
		case "to":
			if toTag != "" && !strings.Contains(h.value, ";tag=") {
				h.value += ";tag=" + toTag
			}
			r.headers = append(r.headers, h)
		}
	}
	return r
}

// uriOf extracts the URI from a From, To or Contact header value.
func uriOf(value string) string {
	if _, rest, ok := strings.Cut(value, "<"); ok {
		uri, _, _ := strings.Cut(rest, ">")
		return uri
	}
	uri, _, _ := strings.Cut(value, ";")
	return strings.TrimSpace(uri)
}

// dialedNumber returns the phone number in a request URI like sip:+4930123@127.0.0.1.
func dialedNumber(uri string) string {
	_, rest, ok := strings.Cut(uri, ":")
	if !ok {
		return ""
	}
	user, _, ok := strings.Cut(rest, "@")
	if !ok {
		return ""
	}
	if u, err := url.PathUnescape(user); err == nil {
		user = u
	}
	user, _, _ = strings.Cut(user, ";")
	var out strings.Builder
	for i, c := range user {
		switch {
		case c >= '0' && c <= '9', c == '*', c == '#', c == '+' && i == 0:
			out.WriteRune(c)
		case c == ' ' || c == '-' || c == '(' || c == ')' || c == '.' || c == '/':
		default:
			return "" // not a phone number
		}
	}
	return out.String()
}

func authParams(value string) map[string]string {
	p := map[string]string{}
	_, rest, _ := strings.Cut(value, " ")
	for _, part := range strings.Split(rest, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			p[strings.ToLower(k)] = strings.Trim(v, `"`)
		}
	}
	return p
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// validAuth checks a digest Authorization header without qop.
func validAuth(value, method, user, realm, password, nonce string) bool {
	p := authParams(value)
	if p["username"] != user || p["realm"] != realm || p["nonce"] != nonce {
		return false
	}
	ha1 := md5hex(user + ":" + realm + ":" + password)
	return p["response"] == md5hex(ha1+":"+nonce+":"+md5hex(method+":"+p["uri"]))
}

func randomToken() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// sdp describes our loopback G.722 stream.
func sdp(port int) []byte {
	return fmt.Appendf(nil, "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n"+
		"m=audio %d RTP/AVP 9\r\na=rtpmap:9 G722/8000\r\na=ptime:20\r\n", port)
}

// sdpPort returns the peer's audio port if it accepts plain-RTP G.722.
func sdpPort(body []byte) (int, error) {
	for _, line := range strings.Split(string(body), "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "m=audio" && f[2] == "RTP/AVP" {
			port, err := strconv.Atoi(f[1])
			for _, pt := range f[3:] {
				if pt == "9" && err == nil && port > 0 {
					return port, nil
				}
			}
		}
	}
	return 0, errors.New("peer offers no plain G.722 audio")
}

const proxyBranch = "z9hG4bKg8xproxy"

// forward adds our Via, as a proxy does before passing a request on.
func forward(req message, port int) message {
	out := message{start: req.start, body: req.body}
	out.add("Via", fmt.Sprintf("SIP/2.0/UDP 127.0.0.1:%d;branch=%s%s", port, proxyBranch, randomToken()))
	out.headers = append(out.headers, req.headers...)
	return out
}

// unforward removes our Via from the response to a forwarded request.
func unforward(resp message, port int) (message, bool) {
	ours := fmt.Sprintf("127.0.0.1:%d;branch=%s", port, proxyBranch)
	out := message{start: resp.start, body: resp.body}
	removed := false
	for _, h := range resp.headers {
		if !removed && canonical(h.name) == "via" {
			first, rest, more := strings.Cut(h.value, ",")
			if !strings.Contains(first, ours) {
				return message{}, false
			}
			removed = true
			if !more {
				continue
			}
			h.value = strings.TrimSpace(rest)
		}
		out.headers = append(out.headers, h)
	}
	return out, removed
}

// isOwnAddress reports whether ip belongs to this phone. The socket listens on
// loopback only, but Calls sends from the address of its network interface.
func isOwnAddress(ip net.IP) bool {
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}
