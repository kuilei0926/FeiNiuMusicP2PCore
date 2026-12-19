package fnp2p

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"

	"fmt"
	"io"
	"net"
	"net/http"

	"runtime"
	"strconv"
	"strings"

	"time"

	"github.com/quic-go/quic-go"
)

type connectConfig struct {
	StunServer string `json:"stunServer"`
}
type visitInfo struct {
	Code *int   `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		NasID   string        `json:"nasId"`
		Connect connectConfig `json:"connectConfig"`
		Apply   struct {
			IP       string        `json:"ip"`
			Port     int           `json:"port"`
			Token    string        `json:"t"`
			Secret   string        `json:"s"`
			Protocol string        `json:"protocol"`
			Connect  connectConfig `json:"connectConfig"`
		} `json:"applyServer"`
	} `json:"data"`
}

type event struct {
	Stage  string `json:"stage"`
	Detail any    `json:"detail"`
}

func md5hex(s string) string { sum := md5.Sum([]byte(s)); return hex.EncodeToString(sum[:]) }
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func fetchVisit(ctx context.Context, fnID string) (*visitInfo, error) {
	body, err := json.Marshal(map[string]string{"fnId": fnID, "lan": "zh-CN"})
	if err != nil {
		return nil, err
	}
	nonceHex, err := randomHex(4)
	if err != nil {
		return nil, err
	}
	nonceNumber, err := strconv.ParseUint(nonceHex, 16, 32)
	if err != nil {
		return nil, err
	}
	nonce := strconv.FormatUint(nonceNumber%900000+100000, 10)
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	path := "/api/v1/visit/info"
	sign := md5hex(strings.Join([]string{"NDzZTVxnRKP8Z0jXg1VAMonaG8akvh", path, nonce, ts, md5hex(string(body)), "zIGtkc3dqZnJpd29qZXJqa2w7c"}, "_"))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://fnos.net"+path, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("authx", fmt.Sprintf("nonce=%s&timestamp=%s&sign=%s", nonce, ts, sign))
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("visit/info HTTP %d", res.StatusCode)
	}
	var v visitInfo
	if err = json.NewDecoder(io.LimitReader(res.Body, maxFrame)).Decode(&v); err != nil {
		return nil, err
	}
	if v.Code == nil {
		return nil, errors.New("visit/info missing business code")
	}
	if *v.Code != 0 {
		return nil, fmt.Errorf("visit/info code=%d msg=%s", *v.Code, v.Msg)
	}
	a := v.Data.Apply
	if a.IP == "" || a.Port < 1 || a.Port > 65535 || v.Data.NasID == "" || len(a.Token) < 16 || a.Secret == "" {
		return nil, errors.New("visit/info missing connection parameters")
	}
	if a.Protocol != "" && a.Protocol != "quic" {
		return nil, fmt.Errorf("unsupported transport %q", a.Protocol)
	}
	return &v, nil
}

func legacyAuthToken(token string) string {
	if len(token) >= 3 && strings.HasPrefix(token, "P") && strings.HasSuffix(token, "J") {
		return token
	}
	return "P" + token[:len(token)/2] + "J"
}

func controlSalt(token string) string {
	if len(token) >= 9 {
		return token[:9] + "`trimcon^js"
	}
	return "trim-connect-client"
}

func visitSecret(secret string) string {
	n := len(secret)
	s := secret[:n/3] + "j" + secret[n/3:]
	s = s[:2*n/3] + "s" + s[2*n/3:]
	return "`ls" + s + "`e"
}

func loginBody(token, runID string, ts int64) []byte {
	return loginBodyWithIPv6(token, runID, ts, false)
}

func loginBodyWithIPv6(token, runID string, ts int64, includeIPv6 bool) []byte {
	sig := md5hex("trim-connect-auth`" + legacyAuthToken(token) + "`" + strconv.FormatInt(ts, 10) + "`" + runID + "`")
	var b []byte
	for _, f := range [][]byte{stringField(1, "0.58.0"), stringField(3, runtime.GOOS), stringField(4, runtime.GOARCH), stringField(6, sig), uintField(7, uint64(ts)), stringField(8, runID)} {
		b = append(b, f...)
	}
	// Login.metas is field 9; client_spec is field 10.
	include := "0"
	if includeIPv6 {
		include = "1"
	}
	meta := append(stringField(1, "stun_include_ipv6"), stringField(2, include)...)
	return append(b, bytesField(9, meta)...)
}

type options struct {
	ctx                     context.Context
	onPeer                  func(quic.Connection, <-chan error) error
	listen                  string
	serveFor                time.Duration
	punchTTL                int
	fnID, mode, stream, out string
	dns                     string
	control, salt           string
	timeout                 time.Duration
	observe                 time.Duration
	insecure, precheck      bool
}

const preferredPunchUDPPort = 5666

func listenPunchUDP(preferredPort int) (*net.UDPConn, error) {
	conn, preferredErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: preferredPort})
	if preferredErr == nil {
		return conn, nil
	}

	conn, fallbackErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if fallbackErr != nil {
		return nil, fmt.Errorf("bind UDP port %d failed (%v), and ephemeral fallback failed: %w", preferredPort, preferredErr, fallbackErr)
	}
	return conn, nil
}

type punchSockets struct {
	v4 *net.UDPConn
	v6 *net.UDPConn
}

func (s *punchSockets) close() {
	if s == nil {
		return
	}
	if s.v6 != nil {
		_ = s.v6.Close()
	}
	if s.v4 != nil {
		_ = s.v4.Close()
	}
}

func listenPunchSockets(preferredPort int) (*punchSockets, error) {
	v4, err := listenPunchUDP(preferredPort)
	if err != nil {
		return nil, err
	}
	set := &punchSockets{v4: v4}
	port := v4.LocalAddr().(*net.UDPAddr).Port
	// IPv6 uses the same port as IPv4 so both families share one coordinated
	// endpoint port. Platforms without IPv6 continue with IPv4.
	if v6, v6Err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6unspecified, Port: port}); v6Err == nil {
		set.v6 = v6
	}
	return set, nil
}

func exchange(s quic.Stream, rw io.ReadWriter, typ int, body []byte, timeout time.Duration) (int, []byte, error) {
	if err := s.SetDeadline(time.Now().Add(timeout)); err != nil {
		return 0, nil, err
	}
	if err := writeFrame(rw, typ, body); err != nil {
		return 0, nil, fmt.Errorf("write type %d: %w", typ, err)
	}
	return readFrame(rw)
}

func run(o options, r *report) error {
	if o.dns != "" {
		net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{Timeout: o.timeout}).DialContext(ctx, "udp", o.dns)
		}}
	}
	parent := o.ctx
	if parent == nil {
		parent = context.Background()
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if o.mode == "serve" {
		ctx, cancel = context.WithCancel(parent)
	} else {
		ctx, cancel = context.WithTimeout(parent, 90*time.Second)
	}
	defer cancel()
	vi, err := fetchVisit(ctx, o.fnID)
	if err != nil {
		return err
	}
	a := vi.Data.Apply
	server := net.JoinHostPort(a.IP, strconv.Itoa(a.Port))
	stunServer := a.Connect.StunServer
	if stunServer == "" {
		stunServer = vi.Data.Connect.StunServer
	}
	r.add("visit/info", map[string]any{"server": server, "nasId": vi.Data.NasID, "stunServer": stunServer})

	var udp *net.UDPConn
	var udp6 *net.UDPConn
	var mapped string
	var localIPv6 string
	var assisted []string
	if (o.mode == "coordinate" || o.mode == "peer" || o.mode == "serve") && !o.precheck {
		if stunServer == "" {
			return errors.New("visit/info did not supply a STUN server")
		}
		sockets, socketErr := listenPunchSockets(preferredPunchUDPPort)
		if socketErr != nil {
			return socketErr
		}
		defer sockets.close()
		udp, udp6 = sockets.v4, sockets.v6
		if udp6 == nil {
			r.add("ipv6_listen_unavailable", map[string]any{"error": "IPv6 UDP socket unavailable"})
		}
		mapped, err = binding(udp, stunServer, o.timeout)
		if err != nil {
			return fmt.Errorf("STUN: %w", err)
		}
		localPort := udp.LocalAddr().(*net.UDPAddr).Port
		assisted, err = assistedAddrs(localPort)
		if err != nil {
			// Android denies netlink interface dumps to ordinary apps. Ask the
			// kernel for the outgoing source address instead of dropping LAN
			// candidates: peers on the same LAN need that endpoint to reply.
			fallback, fallbackErr := routedAssistedAddrs(localPort, stunServer, server)
			if fallbackErr == nil {
				assisted = fallback
				r.add("assisted_addrs_fallback", map[string]any{
					"error": err.Error(),
					"addrs": assisted,
				})
			} else {
				r.add("assisted_addrs_unavailable", map[string]any{
					"error":    err.Error(),
					"fallback": fallbackErr.Error(),
				})
				assisted = nil
			}
		}
		if udp6 != nil {
			ipv6Addrs, ipv6Err := assistedIPv6Addrs(localPort, publicIPv6RouteTargets...)
			if len(ipv6Addrs) > 0 {
				assisted = appendUnique(assisted, ipv6Addrs...)
				localIPv6 = ipv6Addrs[0]
				r.add("ipv6_listen", map[string]any{
					"listenAddr6": udp6.LocalAddr().String(),
					"assisted":    ipv6Addrs,
				})
			} else {
				r.add("ipv6_local_unavailable", map[string]any{"error": fmt.Sprint(ipv6Err)})
			}
		}
		r.add("stun", map[string]any{"mapped": mapped, "localPort": localPort, "assisted": assisted, "listenAddr6": localIPv6, "socketKeptOpen": true})
	}

	conn, err := quic.DialAddr(ctx, server, &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"trimcon"}, InsecureSkipVerify: o.insecure}, &quic.Config{HandshakeIdleTimeout: o.timeout, MaxIdleTimeout: 60 * time.Second, KeepAlivePeriod: 5 * time.Second, EnableDatagrams: true})
	if err != nil {
		return fmt.Errorf("QUIC: %w", err)
	}
	defer conn.CloseWithError(0, "probe complete")
	stopClose := context.AfterFunc(ctx, func() { _ = conn.CloseWithError(0, "cancelled") })
	defer stopClose()
	r.add("quic", map[string]any{"alpn": conn.ConnectionState().TLS.NegotiatedProtocol, "local": conn.LocalAddr().String(), "remote": conn.RemoteAddr().String(), "certificateVerified": !o.insecure})
	s, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	id, err := randomHex(4)
	if err != nil {
		return err
	}
	runID := "p2pv2-" + time.Now().Format("20060102-1504") + "-" + id
	typ, body, err := exchange(s, s, 1, loginBodyWithIPv6(a.Token, runID, time.Now().Unix(), udp6 != nil), o.timeout)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	if typ != 2 {
		return fmt.Errorf("expected LOGIN_RESP=2, got %d", typ)
	}
	fs, err := fields(body)
	if err != nil {
		return err
	}
	if msg := textValue(fs, 3); msg != "" {
		return fmt.Errorf("login rejected: %s", msg)
	}
	r.add("login", map[string]any{"version": textValue(fs, 1), "runId": textValue(fs, 2), "streamId": s.StreamID(), "bodyField": 3, "error": ""})
	if o.mode == "login" {
		if o.observe > 0 {
			_ = s.SetReadDeadline(time.Now().Add(o.observe))
			tail := make([]byte, 16)
			n, tailErr := s.Read(tail)
			r.add("login_observation", map[string]any{"bytesReceived": n, "readError": fmt.Sprint(tailErr), "sentPostLoginBytes": 0})
		}
		return nil
	}
	if o.stream == "new" {
		s.Close()
		s, err = conn.OpenStreamSync(ctx)
		if err != nil {
			return err
		}
		defer s.Close()
	}
	reqType := 11
	var rw io.ReadWriter = s
	if o.control == "aes-cfb" {
		token := legacyAuthToken(a.Token)
		salt := o.salt
		if salt == "auto" {
			salt = controlSalt(token)
		}
		rw = newCFBControl(s, token, salt)
	}
	var reqBody []byte
	var holeKey string
	if udp != nil {
		if addr, err := natProbe(udp, stunServer, runID, min(o.timeout, 2*time.Second)); err == nil {
			r.add("natprobe_prepare", map[string]any{"mapped": addr, "sameAsSTUN": addr == mapped})
		} else {
			r.add("natprobe_prepare_error", map[string]any{"error": err.Error()})
		}
	}
	if o.mode == "ping" {
		reqBody = uintField(2, uint64(time.Now().Unix()*31))
	} else {
		reqType = 14
		tx, err := randomHex(8)
		if err != nil {
			return err
		}
		for _, f := range [][]byte{stringField(1, tx), stringField(2, "tpp-"+vi.Data.NasID)} {
			reqBody = append(reqBody, f...)
		}
		if o.precheck {
			reqBody = append(reqBody, uintField(3, 1)...)
		} else {
			timestamp := time.Now().Unix()
			sign := md5hex(visitSecret(a.Secret) + strconv.FormatInt(timestamp, 10))
			holeKey = visitSecret(a.Secret)
			reqBody = append(reqBody, stringField(4, "quic")...)
			reqBody = append(reqBody, stringField(5, sign)...)
			reqBody = append(reqBody, uintField(6, uint64(timestamp))...)
		}
		if mapped != "" {
			reqBody = append(reqBody, stringField(7, mapped)...)
		}
		for _, addr := range assisted {
			reqBody = append(reqBody, stringField(8, addr)...)
		}
		if mapped != "" {
			reqBody = append(reqBody, stringField(8, "classify:"+mapped)...)
		}
		reqBody = append(reqBody, stringField(8, "feature:hole-control-v1")...)
	}
	r.add("request", map[string]any{"type": reqType, "bodyField": reqType + 1, "bodyBytes": len(reqBody), "streamId": s.StreamID(), "preCheck": o.precheck})
	if err := s.SetDeadline(time.Now().Add(o.timeout)); err != nil {
		return err
	}
	if err := writeFrame(rw, reqType, reqBody); err != nil {
		return fmt.Errorf("write type %d: %w", reqType, err)
	}
	var probeTargets []string
	for {
		typ, body, err = readFrame(rw)
		if err != nil {
			detail := map[string]any{"streamError": err.Error(), "connectionClosed": false}
			select {
			case <-conn.Context().Done():
				detail["connectionClosed"] = true
				detail["connectionError"] = fmt.Sprint(context.Cause(conn.Context()))
			default:
			}
			r.add("response_error", detail)
			return err
		}
		if typ != 19 {
			break
		}
		controlFields, parseErr := fields(body)
		if parseErr != nil {
			return fmt.Errorf("decode CONTROL_MSG: %w", parseErr)
		}
		control := map[string]any{"event": textValue(controlFields, 1)}
		for _, f := range controlFields {
			if f.number == 2 && f.wire == 2 {
				var value any
				if json.Unmarshal(f.data, &value) == nil {
					control["bodyJSON"] = value
					control["bodyBytes"] = len(f.data)
					if control["event"] == "NatHoleNatProbeExecute" && udp != nil {
						if payload, ok := value.(map[string]any); ok {
							if err := answerNatProbe(rw, udp, udp6, payload, runID, mapped, localIPv6, assisted, o.timeout, r); err != nil {
								return fmt.Errorf("answer NAT probe: %w", err)
							}
						}
					}
					if eventName, ok := control["event"].(string); ok && eventName == "NatHoleNatProbeResult" {
						if payload, ok := value.(map[string]any); ok {
							for _, key := range []string{"addrs", "endpoints"} {
								if values, ok := payload[key].([]any); ok {
									for _, candidate := range values {
										if addr, ok := candidate.(string); ok && addr != "" {
											probeTargets = append(probeTargets, addr)
										}
									}
								}
							}
						}
					}
					continue
				}
				inner, innerErr := fields(f.data)
				if innerErr != nil {
					control["bodyParseError"] = innerErr.Error()
					control["bodyBytes"] = len(f.data)
					control["bodyHex"] = hex.EncodeToString(f.data)
					break
				}
				var decoded []map[string]any
				for _, value := range inner {
					item := map[string]any{"field": value.number, "wire": value.wire}
					if value.wire == 0 {
						item["value"] = value.integer
					} else if value.wire == 2 {
						item["text"] = string(value.data)
					}
					decoded = append(decoded, item)
				}
				control["bodyFields"] = decoded
				control["bodyBytes"] = len(f.data)
			}
		}
		r.add("control_msg", control)
	}
	fs, err = fields(body)
	if err != nil {
		return err
	}
	if o.mode == "ping" {
		if typ != 12 {
			return fmt.Errorf("expected PONG=12, got %d", typ)
		}
		if msg := textValue(fs, 1); msg != "" {
			return fmt.Errorf("pong error: %s", msg)
		}
		r.add("pong", map[string]any{"type": typ, "bodyField": typ + 1})
		return nil
	}
	if typ != 16 {
		return fmt.Errorf("expected NAT_HOLE_RESP=16, got %d", typ)
	}
	var candidates, assistedRemote []string
	var behavior map[string]any
	for _, f := range fs {
		if f.number == 4 {
			candidates = append(candidates, string(f.data))
		}
		if f.number == 5 {
			assistedRemote = append(assistedRemote, string(f.data))
		}
		if f.number == 6 {
			b, err := fields(f.data)
			if err != nil {
				return err
			}
			behavior = map[string]any{}
			names := map[int]string{1: "role", 2: "mode", 3: "ttl", 4: "sendDelayMs", 5: "readTimeout", 7: "sendRandomPorts", 8: "listenRandomPorts"}
			for _, v := range b {
				if name, ok := names[v.number]; ok {
					if v.wire == 0 {
						behavior[name] = v.integer
					} else {
						behavior[name] = string(v.data)
					}
				}
			}
		}
	}
	r.add("nat_hole_resp", map[string]any{"type": typ, "bodyField": 17, "transactionId": textValue(fs, 1), "sid": textValue(fs, 2), "protocol": textValue(fs, 3), "candidateAddrs": candidates, "assistedAddrs": assistedRemote, "detectBehavior": behavior, "error": textValue(fs, 7)})
	if msg := textValue(fs, 7); msg != "" {
		return fmt.Errorf("NAT_HOLE_RESP error: %s", msg)
	}
	r.CoordinateOK = true
	if o.mode == "peer" || o.mode == "serve" {
		targets := append(append(append([]string{}, candidates...), assistedRemote...), probeTargets...)
		ttl := 0
		if n, ok := behavior["ttl"].(uint64); ok {
			ttl = int(n)
		}
		if o.punchTTL >= 0 {
			ttl = o.punchTTL
		}
		endpoints := append([]string{mapped}, assisted...)
		punchBudget := min(o.timeout, 10*time.Second)
		attemptDeadline := time.Now().Add(punchBudget)
		var remote *net.UDPAddr
		var peerUDP *net.UDPConn
		peerNetwork := ""
		hasV4 := hasIPv4Candidate(targets)
		if udp6 != nil && hasIPv6Candidate(targets) {
			v6Timeout := min(4*time.Second, punchBudget)
			remote, err = punch(udp6, "udp6", textValue(fs, 2), holeKey, controlSalt(legacyAuthToken(a.Token)), targets, endpoints, 0, v6Timeout, hasV4, r)
			if err == nil {
				peerUDP = udp6
				peerNetwork = "udp6"
			} else if hasV4 {
				r.add("ipv6_fallback", map[string]any{"error": err.Error()})
			}
		}
		if remote == nil && hasV4 {
			remaining := time.Until(attemptDeadline)
			if remaining < time.Second {
				remaining = time.Second
			}
			remote, err = punch(udp, "udp4", textValue(fs, 2), holeKey, controlSalt(legacyAuthToken(a.Token)), targets, endpoints, ttl, remaining, false, r)
			if err == nil {
				peerUDP = udp
				peerNetwork = "udp4"
			}
		}
		if remote == nil && err == nil {
			err = errors.New("no usable UDP candidates")
		}
		reportBody := stringField(1, textValue(fs, 2))
		if err == nil {
			reportBody = append(reportBody, uintField(2, 1)...)
		}
		_ = s.SetWriteDeadline(time.Now().Add(o.timeout))
		if reportErr := writeFrame(rw, 18, reportBody); reportErr != nil {
			r.add("nat_hole_report_error", map[string]any{"error": reportErr.Error()})
		}
		if err != nil {
			return err
		}
		r.add("hole_ok", map[string]any{"local": peerUDP.LocalAddr().String(), "remote": remote.String(), "network": peerNetwork})
		peer, err := quic.Dial(ctx, peerUDP, remote, &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"trimcon"}, InsecureSkipVerify: true}, &quic.Config{HandshakeIdleTimeout: o.timeout, MaxIdleTimeout: 30 * time.Second, KeepAlivePeriod: 2 * time.Second, EnableDatagrams: true})
		if err != nil {
			return fmt.Errorf("peer QUIC: %w", err)
		}
		defer peer.CloseWithError(0, "probe complete")
		r.add("peer_quic", map[string]any{"local": peer.LocalAddr().String(), "remote": peer.RemoteAddr().String(), "alpn": peer.ConnectionState().TLS.NegotiatedProtocol, "network": peerNetwork})
		dataStream, err := peer.OpenStreamSync(ctx)
		if err != nil {
			return err
		}
		defer dataStream.Close()
		_ = dataStream.SetDeadline(time.Now().Add(o.timeout))
		req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
		req.Close = true
		if err := req.Write(dataStream); err != nil {
			return fmt.Errorf("peer HTTP write: %w", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(dataStream), req)
		if err != nil {
			return fmt.Errorf("peer HTTP read: %w", err)
		}
		defer resp.Body.Close()
		payload, err := io.ReadAll(io.LimitReader(resp.Body, maxFrame))
		if err != nil {
			return fmt.Errorf("peer HTTP body: %w", err)
		}
		r.add("peer_http", map[string]any{"status": resp.StatusCode, "server": resp.Header.Get("Server"), "contentType": resp.Header.Get("Content-Type"), "bodyBytes": len(payload), "bodyPrefix": string(payload[:min(len(payload), 100)])})
		r.P2pDataOK = resp.StatusCode == http.StatusOK && len(payload) > 0
		resp.Body.Close()
		dataStream.Close()
		if o.onPeer != nil {
			if !r.P2pDataOK {
				return errors.New("peer HTTP verification failed")
			}
			_ = s.SetDeadline(time.Time{})
			controlErrors := keepControl(ctx, s, rw, runID, udp, udp6, mapped, localIPv6, assisted, o.timeout, r)
			return o.onPeer(peer, controlErrors)
		}
	}
	return nil
}
