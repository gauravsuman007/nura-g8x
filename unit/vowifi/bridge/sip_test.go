package main

import "testing"

func TestDialedNumber(t *testing.T) {
	for uri, want := range map[string]string{
		"sip:+4930123456@127.0.0.1":     "+4930123456",
		"sip:030%20123-456@127.0.0.1":   "030123456",
		"sip:*100%23@127.0.0.1:5075":    "*100#",
		"sip:alice@example.org":         "",
		"sip:127.0.0.1":                 "",
		"sip:112;user=phone@127.0.0.1":  "112",
		"sip:0%0d%0aBYE@127.0.0.1:5075": "",
	} {
		if got := dialedNumber(uri); got != want {
			t.Errorf("%s: %q, want %q", uri, got, want)
		}
	}
}

func TestAuthAndMessage(t *testing.T) {
	ha1 := md5hex("g8x:g8x-vowifi:secret")
	resp := md5hex(ha1 + ":n1:" + md5hex("REGISTER:sip:127.0.0.1:5075"))
	raw := "REGISTER sip:127.0.0.1:5075 SIP/2.0\r\nv: SIP/2.0/UDP 127.0.0.1:1;branch=z9\r\nt: <sip:g8x@127.0.0.1>\r\n" +
		`Authorization: Digest username="g8x", realm="g8x-vowifi", nonce="n1", uri="sip:127.0.0.1:5075", response="` + resp + "\"\r\n\r\n"
	m, err := parseMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !validAuth(m.get("Authorization"), "REGISTER", "g8x", "g8x-vowifi", "secret", "n1") {
		t.Error("good digest refused")
	}
	if validAuth(m.get("Authorization"), "REGISTER", "g8x", "g8x-vowifi", "wrong", "n1") {
		t.Error("bad password accepted")
	}
	if r := response(m, 200, "OK", "x"); r.get("To") != "<sip:g8x@127.0.0.1>;tag=x" || r.get("Via") == "" {
		t.Errorf("response headers: %+v", r.headers)
	}
}

func TestSDPPort(t *testing.T) {
	if p, err := sdpPort(sdp(4000)); err != nil || p != 4000 {
		t.Errorf("own SDP: %d %v", p, err)
	}
	if _, err := sdpPort([]byte("m=audio 4000 RTP/AVP 8 0\r\n")); err == nil {
		t.Error("accepted an offer without G.722")
	}
}

func TestForward(t *testing.T) {
	req := message{start: "OPTIONS sip:g8x@127.0.0.1 SIP/2.0"}
	req.add("Via", "SIP/2.0/UDP 10.0.0.1:9;branch=z9hG4bKa")
	req.add("CSeq", "1 OPTIONS")
	back, ok := unforward(response(forward(req, 5060), 200, "OK", "t"), 5060)
	if !ok || back.get("Via") != req.get("Via") || len(back.headers) != 2 {
		t.Errorf("round trip: %v %+v", ok, back.headers)
	}
	if _, ok := unforward(response(req, 200, "OK", "t"), 5060); ok {
		t.Error("accepted a response we did not forward")
	}
}
