//go:build linux

// g8x-vowifi makes Wi-Fi calling appear in GNOME Calls on the LG G8x: a SIP
// account on 127.0.0.1 for Calls, bridged to the carrier's IMS over Wi-Fi with
// ims-go (GPL-3.0). It is signed in to the carrier only while Calls is signed in
// here. SIGUSR1 signs out (before suspend), SIGUSR2 allows it again.
// Experimental. Built by the nura-g8x-tweaks package (inside ims-go).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/damonto/ims-go"
	imsvoice "github.com/damonto/ims-go/ims/voice"
	ts43 "github.com/damonto/ts43-go"
	qcom "github.com/damonto/wwan-go/qcom"
	wwanqrtr "github.com/damonto/wwan-go/qcom/qrtr"
)

const (
	sipUser = "g8x"
	realm   = "g8x-vowifi"
)

// Emergency calls must use the mobile line: this path sends no location and is experimental.
var emergencyNumbers = map[string]bool{"110": true, "112": true, "911": true, "999": true, "000": true, "08": true, "118": true, "119": true}

type carrier struct {
	client *ims.Client
	events *ims.VoiceEvents
	status *ims.Events
}

type activeCall struct {
	outgoing    bool
	invite      message      // the INVITE received (outgoing) or sent (incoming)
	peer        *net.UDPAddr // Calls' SIP address
	localTag    string
	remoteTo    string // incoming: Calls' To header with its tag
	target      string // incoming: Calls' contact
	cseq        int
	lastReply   []byte
	rtp         *net.UDPConn
	rtpPeer     int
	call        *imsvoice.Call
	answered    bool // 200 sent or received on the Calls side
	cancelled   bool
	cancelDial  context.CancelFunc
	cancelAudio context.CancelFunc
}

type dialResult struct {
	for_ *activeCall
	call *imsvoice.Call
	err  error
}

type connectResult struct {
	c   *carrier
	err error
}

type server struct {
	sip        *net.UDPConn
	port       int
	password   string
	configDir  string
	imei       string
	nonce      string
	account    *net.UDPAddr // where Calls is registered from
	contact    string
	expires    time.Time
	suspended  bool
	carrier    *carrier
	connecting context.CancelFunc
	retryAt    time.Time
	call       *activeCall
	dialed     chan dialResult
	connected  chan connectResult
	answered   chan error
}

func main() {
	listen := flag.Int("port", 5060, "SIP port on 127.0.0.1")
	configDir := flag.String("carrier-config-dir", "/usr/share/nura-g8x-tweaks/vowifi", "directory with ims.json and wfc.json")
	passwordFile := flag.String("password-file", "", "password GNOME Calls signs in with (required)")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(*listen, *configDir, *passwordFile, os.Getenv("G8X_IMEI")); err != nil {
		slog.Error("g8x-vowifi", "err", err)
		os.Exit(1)
	}
}

func run(port int, configDir, passwordFile, imei string) error {
	setReady(false)
	secret, err := os.ReadFile(passwordFile)
	if err != nil {
		return err
	}
	if imei == "" || len(strings.TrimSpace(string(secret))) < 16 {
		return errors.New("need G8X_IMEI and a password of at least 16 characters")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return err
	}
	s := &server{sip: conn, port: port, password: strings.TrimSpace(string(secret)), configDir: configDir, imei: imei,
		nonce: randomToken(), dialed: make(chan dialResult), connected: make(chan connectResult), answered: make(chan error)}

	type packet struct {
		data []byte
		from *net.UDPAddr
	}
	packets := make(chan packet, 16)
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			packets <- packet{append([]byte(nil), buf[:n]...), from}
		}
	}()
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	slog.Info("waiting for GNOME Calls", "port", port)

	for {
		var incoming <-chan ims.IncomingCall
		var events <-chan ims.CallEvent
		var states <-chan ims.ClientState
		if s.carrier != nil {
			incoming, events = s.carrier.events.Incoming, s.carrier.events.Events
			states = s.carrier.status.State
		}
		select {
		case sig := <-signals:
			switch sig {
			case syscall.SIGUSR1:
				slog.Info("signing out for suspend")
				s.suspended = true
				s.disconnect()
			case syscall.SIGUSR2:
				s.suspended, s.retryAt = false, time.Now().Add(5*time.Second)
			default:
				s.disconnect()
				return nil
			}
		case p := <-packets:
			if m, err := parseMessage(p.data); err == nil && isOwnAddress(p.from.IP) {
				if m.isResponse() {
					s.onResponse(m, p.from)
				} else {
					s.onRequest(m, p.from)
				}
			}
		case in := <-incoming:
			s.onCarrierCall(in)
		case ev := <-events:
			s.onCarrierEvent(ev)
		case st, ok := <-states:
			if ok {
				setReady(st.Status == ims.StatusRegistered)
			}
		case r := <-s.dialed:
			s.onDialed(r)
		case err := <-s.answered:
			if err != nil {
				slog.Warn("answering the carrier call failed", "err", err)
				s.endCall(500)
			} else if s.call != nil {
				s.startAudio()
			}
		case r := <-s.connected:
			s.connecting = nil
			switch {
			case r.err != nil:
				slog.Warn("carrier sign-in failed", "err", r.err)
				s.retryAt = time.Now().Add(30 * time.Second)
			case !s.wanted():
				r.c.close()
			default:
				s.carrier = r.c
				setReady(true)
				slog.Info("Wi-Fi calling ready")
			}
		case <-tick.C:
			if s.account != nil && time.Now().After(s.expires) {
				slog.Info("GNOME Calls registration expired")
				s.account = nil
			}
			if !s.wanted() {
				s.disconnect()
			} else if s.carrier == nil && s.connecting == nil && time.Now().After(s.retryAt) {
				s.connect()
			}
		}
	}
}

func (s *server) wanted() bool { return s.account != nil && !s.suspended }

// setReady keeps the file that shows the Wi-Fi calling icon in the top bar.
func setReady(on bool) {
	dir := os.Getenv("RUNTIME_DIRECTORY") // set by systemd (RuntimeDirectory=)
	if dir == "" {
		return
	}
	path := filepath.Join(dir, "ready")
	var err error
	if on {
		err = os.WriteFile(path, nil, 0o600)
	} else if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		slog.Warn("status file", "err", err)
	}
}

func (c *carrier) close() {
	c.events.Close()
	c.status.Close()
	if err := c.client.Close(); err != nil {
		slog.Warn("carrier sign-out", "err", err)
	}
}

func (s *server) connect() {
	ctx, cancel := context.WithCancel(context.Background())
	s.connecting = cancel
	go func() {
		c, err := openCarrier(ctx, s.configDir, s.imei)
		s.connected <- connectResult{c, err}
	}()
}

func (s *server) disconnect() {
	if s.connecting != nil {
		s.connecting() // its result still arrives and is discarded
	}
	if s.carrier != nil {
		s.endCall(480)
		setReady(false)
		s.carrier.close()
		s.carrier = nil
		slog.Info("signed out from the carrier")
	}
}

func openCarrier(ctx context.Context, dir, imei string) (*carrier, error) {
	profiles, wfc := new(ims.CarrierProfiles), new(ts43.WFCConfigs)
	for name, dst := range map[string]any{"ims.json": profiles, "wfc.json": wfc} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, dst); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	transport, err := wwanqrtr.Open(ctx)
	if err != nil {
		return nil, err
	}
	sim, err := qcom.NewClient(transport, qcom.WithSlot(1))
	if err != nil {
		transport.Close()
		return nil, err
	}
	// Switches slots only if slot 1 is not active.
	if err := sim.ActivateSlot(ctx); err != nil {
		sim.Close()
		return nil, err
	}
	reader, err := ims.NewQCOMClient(sim, ims.QCOMClientConfig{})
	if err != nil {
		sim.Close()
		return nil, err
	}
	// Info logs from the library contain subscriber identities: keep warnings only.
	quiet := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	client, err := ims.New(reader, &ims.Config{
		Carriers: profiles, WFC: wfc, Logger: quiet,
		Terminal: ims.TerminalInfo{ID: imei},
		Access:   ims.VoWiFi(ims.VoWiFiConfig{}),
		// A registration group makes Close() deregister from the carrier.
		IMS: ims.ServiceConfig{RegistrationGroup: ims.NewRegistrationGroup()},
	})
	if err != nil {
		reader.Close()
		return nil, err
	}
	c := &carrier{client, client.Voice().Events(), client.Events()}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := client.Connect(cctx); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (s *server) write(data []byte, to *net.UDPAddr) {
	if _, err := s.sip.WriteToUDP(data, to); err != nil {
		slog.Warn("SIP send", "err", err)
	}
}

func (s *server) reply(req message, from *net.UDPAddr, code int, reason string) {
	s.write(response(req, code, reason, randomToken()).bytes(), from)
}

// replyInvite answers the pending INVITE of an outgoing call.
func (s *server) replyInvite(c *activeCall, code int, reason string) {
	r := response(c.invite, code, reason, c.localTag)
	if code > 100 && code < 300 {
		r.add("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", sipUser, s.port))
	}
	if code == 200 {
		r.add("Content-Type", "application/sdp")
		r.body = sdp(c.rtp.LocalAddr().(*net.UDPAddr).Port)
	}
	c.lastReply = r.bytes()
	s.write(c.lastReply, c.peer)
}

func sameAddr(a, b *net.UDPAddr) bool { return a != nil && b != nil && a.Port == b.Port && a.IP.Equal(b.IP) }

func (s *server) onRequest(m message, from *net.UDPAddr) {
	method, uri := m.request()
	c := s.call
	inCall := c != nil && m.get("Call-ID") == c.invite.get("Call-ID") && sameAddr(from, c.peer)
	switch method {
	case "REGISTER":
		s.onRegister(m, from)
	case "OPTIONS":
		// After signing in, Calls checks its binding by sending OPTIONS to its own
		// address. As the proxy we must deliver it back, or Calls stops renewing.
		if sameAddr(from, s.account) && strings.HasPrefix(uri, "sip:"+sipUser+"@") {
			s.write(forward(m, s.port).bytes(), from)
		} else {
			s.reply(m, from, 200, "OK")
		}
	case "INVITE":
		switch {
		case inCall && m.get("CSeq") == c.invite.get("CSeq") && c.outgoing:
			s.write(c.lastReply, from) // retransmission
		case inCall && c.answered: // re-INVITE: nothing changes on our side
			r := response(m, 200, "OK", c.localTag)
			r.add("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", sipUser, s.port))
			r.add("Content-Type", "application/sdp")
			r.body = sdp(c.rtp.LocalAddr().(*net.UDPAddr).Port)
			s.write(r.bytes(), from)
		case !sameAddr(from, s.account):
			s.reply(m, from, 403, "Forbidden") // only the signed-in Calls may dial
		default:
			s.onDial(m, uri, from)
		}
	case "ACK":
	case "CANCEL":
		s.reply(m, from, 200, "OK")
		if inCall && c.outgoing && !c.answered {
			s.endCall(487)
		}
	case "BYE":
		s.reply(m, from, 200, "OK")
		if inCall {
			c.answered, c.cancelled = false, true // Calls already ended its side
			s.endCall(0)
		}
	case "UPDATE", "INFO":
		s.reply(m, from, 200, "OK")
	default:
		s.reply(m, from, 405, "Method Not Allowed")
	}
}

func (s *server) onRegister(m message, from *net.UDPAddr) {
	if !validAuth(m.get("Authorization"), "REGISTER", sipUser, realm, s.password, s.nonce) {
		r := response(m, 401, "Unauthorized", randomToken())
		r.add("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5`, realm, s.nonce))
		s.write(r.bytes(), from)
		return
	}
	contact := m.get("Contact")
	seconds := 180
	if v, err := strconv.Atoi(m.get("Expires")); err == nil {
		seconds = min(v, 600)
	}
	if _, v, ok := strings.Cut(contact, ";expires="); ok {
		v, _, _ = strings.Cut(v, ";")
		if n, err := strconv.Atoi(v); err == nil {
			seconds = min(n, 600)
		}
	}
	r := response(m, 200, "OK", randomToken())
	if seconds > 0 {
		if s.account == nil {
			slog.Info("GNOME Calls signed in")
			s.retryAt = time.Time{}
		}
		s.account, s.contact, s.expires = from, uriOf(contact), time.Now().Add(time.Duration(seconds)*time.Second+30*time.Second)
		// The binding must come back as sent: Calls only renews a contact it recognises.
		// It then also uses that address (one of this phone's own) for its audio.
		r.add("Contact", fmt.Sprintf("<%s>;expires=%d", uriOf(contact), seconds))
		r.add("Expires", strconv.Itoa(seconds))
	} else {
		slog.Info("GNOME Calls signed out")
		s.account = nil
	}
	s.write(r.bytes(), from)
}

func listenRTP() (*net.UDPConn, error) {
	return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
}

// onDial starts a call that the user placed in GNOME Calls.
func (s *server) onDial(m message, uri string, from *net.UDPAddr) {
	number := dialedNumber(uri)
	switch {
	case s.call != nil:
		s.reply(m, from, 486, "Busy Here")
		return
	case number == "":
		s.reply(m, from, 404, "Not Found")
		return
	case emergencyNumbers[number]:
		slog.Warn("refused an emergency number: use the mobile line")
		s.reply(m, from, 403, "Use the mobile line for emergencies")
		return
	case s.carrier == nil:
		s.reply(m, from, 503, "Wi-Fi calling not ready")
		return
	}
	port, err := sdpPort(m.body)
	if err != nil {
		s.reply(m, from, 488, "Not Acceptable Here")
		return
	}
	rtp, err := listenRTP()
	if err != nil {
		s.reply(m, from, 500, "Server Error")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	c := &activeCall{outgoing: true, invite: m, peer: from, localTag: randomToken(), rtp: rtp, rtpPeer: port, cancelDial: cancel}
	s.call = c
	slog.Info("outgoing call")
	s.replyInvite(c, 100, "Trying")
	client := s.carrier.client
	go func() {
		call, err := client.Voice().Dial(ctx, imsvoice.DialRequest{To: number})
		cancel()
		s.dialed <- dialResult{c, call, err}
	}()
}

func hangup(call *imsvoice.Call) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := call.Hangup(ctx); err != nil {
			slog.Debug("hangup", "err", err)
		}
	}()
}

func (s *server) onDialed(r dialResult) {
	c := s.call
	if c == nil || c != r.for_ {
		if r.call != nil {
			hangup(r.call) // the user gave up while it was connecting
		}
		return
	}
	if r.err != nil {
		slog.Warn("call failed", "err", r.err)
		s.endCall(480)
		return
	}
	c.call, c.answered = r.call, true
	s.replyInvite(c, 200, "OK")
	s.startAudio()
}

func (s *server) startAudio() {
	c := s.call
	if c == nil || c.call == nil || c.cancelAudio != nil || !c.call.Media().Negotiated {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancelAudio = cancel
	go func() {
		if err := bridge(ctx, c.call, c.rtp, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: c.rtpPeer}); err != nil {
			slog.Warn("call audio stopped", "err", err)
		}
	}()
}

// request builds an in-dialog or INVITE-related request toward GNOME Calls.
func (s *server) request(c *activeCall, method, uri, to, branch string, cseq int) message {
	r := message{start: method + " " + uri + " SIP/2.0"}
	r.add("Via", fmt.Sprintf("SIP/2.0/UDP 127.0.0.1:%d;branch=%s", s.port, branch))
	r.add("Max-Forwards", "70")
	from, dest := c.invite.get("From"), to
	if c.outgoing { // we are the callee: swap the dialog's From and To
		from, dest = c.invite.get("To")+";tag="+c.localTag, c.invite.get("From")
	}
	r.add("From", from)
	r.add("To", dest)
	r.add("Call-ID", c.invite.get("Call-ID"))
	r.add("CSeq", fmt.Sprintf("%d %s", cseq, method))
	r.add("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", sipUser, s.port))
	return r
}

func branchOf(m message) string {
	_, b, _ := strings.Cut(m.get("Via"), "branch=")
	b, _, _ = strings.Cut(b, ";")
	return b
}

// onCarrierCall rings GNOME Calls for a call arriving over Wi-Fi.
func (s *server) onCarrierCall(in ims.IncomingCall) {
	reject := func(code int, reason string) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = in.Call.Reject(ctx, code, reason)
		}()
	}
	if in.Call == nil {
		return
	}
	if s.call != nil {
		reject(486, "Busy Here")
		return
	}
	rtp, err := listenRTP()
	if s.account == nil || err != nil {
		reject(480, "Temporarily Unavailable")
		return
	}
	caller := dialedNumber("sip:" + in.FromNumber + "@x")
	if caller == "" {
		caller = "anonymous"
	}
	c := &activeCall{peer: s.account, localTag: randomToken(), rtp: rtp, call: in.Call, cseq: 1}
	r := message{start: "INVITE " + s.contact + " SIP/2.0"}
	r.add("Via", fmt.Sprintf("SIP/2.0/UDP 127.0.0.1:%d;branch=z9hG4bK%s", s.port, randomToken()))
	r.add("Max-Forwards", "70")
	r.add("From", fmt.Sprintf("<sip:%s@127.0.0.1>;tag=%s", caller, c.localTag))
	r.add("To", "<"+s.contact+">")
	r.add("Call-ID", randomToken())
	r.add("CSeq", "1 INVITE")
	r.add("Contact", fmt.Sprintf("<sip:%s@127.0.0.1:%d>", sipUser, s.port))
	r.add("Content-Type", "application/sdp")
	r.body = sdp(rtp.LocalAddr().(*net.UDPAddr).Port)
	c.invite = r
	s.call = c
	slog.Info("incoming call")
	s.write(r.bytes(), c.peer)
}

func (s *server) onResponse(m message, from *net.UDPAddr) {
	if strings.HasSuffix(m.get("CSeq"), "OPTIONS") && sameAddr(from, s.account) {
		if back, ok := unforward(m, s.port); ok {
			s.write(back.bytes(), from)
		}
		return
	}
	c := s.call
	if c == nil || c.outgoing || !sameAddr(from, c.peer) || m.get("Call-ID") != c.invite.get("Call-ID") || !strings.HasSuffix(m.get("CSeq"), "INVITE") {
		return
	}
	code := m.status()
	_, uri := c.invite.request()
	switch {
	case code < 200:
	case code < 300:
		c.target, c.remoteTo = uriOf(m.get("Contact")), m.get("To")
		s.write(s.request(c, "ACK", c.target, c.remoteTo, "z9hG4bK"+randomToken(), 1).bytes(), from)
		if c.answered {
			return // retransmitted 200
		}
		port, err := sdpPort(m.body)
		c.answered, c.rtpPeer = true, port
		if err != nil {
			slog.Warn("Calls answered without usable audio", "err", err)
			s.endCall(488)
			return
		}
		call := c.call
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.answered <- call.Answer(ctx, imsvoice.MediaOffer{})
		}()
	default: // declined in GNOME Calls
		s.write(s.request(c, "ACK", uri, m.get("To"), branchOf(c.invite), 1).bytes(), from)
		call := c.call
		s.release(c)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = call.Reject(ctx, 486, "Busy Here")
		}()
	}
}

func (s *server) onCarrierEvent(ev ims.CallEvent) {
	c := s.call
	if c == nil {
		return
	}
	// While dialing, the call's ID is not known yet; there is only ever one call.
	if c.call != nil && ev.CallID != c.call.ID() {
		return
	}
	switch ev.State {
	case imsvoice.CallStateRinging, imsvoice.CallStateEarlyMedia:
		if c.outgoing && !c.answered {
			s.replyInvite(c, 180, "Ringing")
		}
	case imsvoice.CallStateConfirmed, imsvoice.CallStateActive:
		if c.answered {
			s.startAudio()
		}
	case imsvoice.CallStateEnded, imsvoice.CallStateFailed:
		if c.call != nil {
			slog.Info("call ended by the other side or the network", "cause", ev.Cause)
			c.call = nil
			s.endCall(480)
		}
	}
}

func (s *server) release(c *activeCall) {
	if c.cancelDial != nil {
		c.cancelDial()
	}
	if c.cancelAudio != nil {
		c.cancelAudio()
	}
	c.rtp.Close()
	if s.call == c {
		s.call = nil
	}
}

// endCall ends both sides. code is the failure sent for a not yet answered outgoing call.
func (s *server) endCall(code int) {
	c := s.call
	if c == nil {
		return
	}
	switch {
	case c.cancelled:
	case c.answered && c.outgoing:
		s.write(s.request(c, "BYE", uriOf(c.invite.get("Contact")), "", "z9hG4bK"+randomToken(), 100).bytes(), c.peer)
	case c.answered:
		s.write(s.request(c, "BYE", c.target, c.remoteTo, "z9hG4bK"+randomToken(), 2).bytes(), c.peer)
	case c.outgoing && code > 0:
		reason := "Temporarily Unavailable"
		if code == 487 {
			reason = "Request Terminated"
		}
		s.replyInvite(c, code, reason)
	case !c.outgoing:
		_, uri := c.invite.request()
		s.write(s.request(c, "CANCEL", uri, c.invite.get("To"), branchOf(c.invite), 1).bytes(), c.peer)
	}
	if c.call != nil {
		hangup(c.call)
	}
	s.release(c)
	slog.Info("call closed")
}
