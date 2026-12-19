package fnp2p

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

type fragmentReader struct{ r io.Reader }

func (f fragmentReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return f.r.Read(p)
}

type fragmentWriter struct{ bytes.Buffer }

func (f *fragmentWriter) Write(p []byte) (int, error) {
	if len(p) > 2 {
		p = p[:2]
	}
	return f.Buffer.Write(p)
}

func TestTypedEnvelopeGolden(t *testing.T) {
	cases := []struct {
		typ  int
		want []byte
	}{
		{1, []byte{8, 1, 18, 0}},
		{2, []byte{8, 2, 26, 0}},
		{11, []byte{8, 11, 98, 0}},
		{12, []byte{8, 12, 106, 0}},
		{14, []byte{8, 14, 122, 0}},
		{16, []byte{8, 16, 138, 1, 0}},
	}
	for _, c := range cases {
		if got := wrap(c.typ, nil); !bytes.Equal(got, c.want) {
			t.Errorf("type %d: got %x want %x", c.typ, got, c.want)
		}
	}
}
func TestLegacySharedBodyRejected(t *testing.T) {
	if _, _, err := unwrap([]byte{8, 14, 18, 0}); err == nil {
		t.Fatal("legacy body field 2 accepted for NatHoleVisitor")
	}
}
func TestFragmentedAndCoalescedFrames(t *testing.T) {
	var b fragmentWriter
	body := stringField(2, "session")
	if err := writeFrame(&b, 2, body); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(&b, 12, nil); err != nil {
		t.Fatal(err)
	}
	reader := fragmentReader{bytes.NewReader(b.Bytes())}
	typ, got, err := readFrame(reader)
	if err != nil || typ != 2 || !bytes.Equal(got, body) {
		t.Fatalf("first frame: %d %x %v", typ, got, err)
	}
	typ, got, err = readFrame(reader)
	if err != nil || typ != 12 || len(got) != 0 {
		t.Fatalf("second frame: %d %x %v", typ, got, err)
	}
	if _, _, err = readFrame(reader); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}
func TestTruncatedAndOversizedFrames(t *testing.T) {
	for _, b := range [][]byte{{0, 0}, append([]byte{0, 0, 0, 0, 0, 0, 0, 9}, 8, 2, 26)} {
		if _, _, err := readFrame(bytes.NewReader(b)); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
	var h [8]byte
	binary.BigEndian.PutUint64(h[:], maxFrame+1)
	if _, _, err := readFrame(bytes.NewReader(h[:])); err == nil {
		t.Fatal("unbounded frame accepted")
	}
}
func TestMalformedProtobuf(t *testing.T) {
	for _, b := range [][]byte{{0}, {128}, {10, 255}, {10, 4, 1}, {13, 1}, {8, 128}} {
		if _, err := fields(b); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
}
func bindingFixture(tx []byte, ipv6 bool) []byte {
	b := make([]byte, 20)
	binary.BigEndian.PutUint16(b[:2], 0x101)
	copy(b[4:8], stunCookie)
	copy(b[8:20], tx)
	// A non-aligned SOFTWARE attribute checks required 32-bit padding.
	b = append(b, 0x80, 0x22, 0, 1, 'x', 0, 0, 0)
	ip := net.ParseIP("198.51.100.7").To4()
	family := byte(1)
	if ipv6 {
		ip = net.ParseIP("2001:db8::1234").To16()
		family = 2
	}
	value := []byte{0, family, 0, 0}
	binary.BigEndian.PutUint16(value[2:4], uint16(45678)^0x2112)
	mask := append(append([]byte(nil), stunCookie...), tx...)
	for i, c := range ip {
		value = append(value, c^mask[i])
	}
	b = append(b, 0, 0x20, 0, byte(len(value)))
	b = append(b, value...)
	binary.BigEndian.PutUint16(b[2:4], uint16(len(b)-20))
	return b
}
func TestBindingAddressLayout(t *testing.T) {
	tx := []byte("abcdefghijkl")
	for _, c := range []struct {
		v6   bool
		want string
	}{{false, "198.51.100.7:45678"}, {true, "[2001:db8::1234]:45678"}} {
		got, err := parseBinding(bindingFixture(tx, c.v6), tx)
		if err != nil || got != c.want {
			t.Fatalf("got %s err %v want %s", got, err, c.want)
		}
	}
	b := bindingFixture(tx, false)
	b[8] ^= 1
	if _, err := parseBinding(b, tx); err == nil {
		t.Fatal("wrong STUN transaction accepted")
	}
	b = bindingFixture(tx, false)
	if _, err := parseBinding(b[:len(b)-1], tx); err == nil {
		t.Fatal("truncated STUN response accepted")
	}
}

func TestOldReportedPCAddressWasOffsetBug(t *testing.T) {
	tx := []byte("abcdefghijkl")
	b := make([]byte, 20)
	binary.BigEndian.PutUint16(b[:2], 0x101)
	binary.BigEndian.PutUint16(b[2:4], 12)
	copy(b[4:8], stunCookie)
	copy(b[8:20], tx)
	b = append(b, 0, 0x20, 0, 8, 0, 1, 0xec, 0x12, 0x96, 0x1e, 0x0c, 0x2b)
	got, err := parseBinding(b, tx)
	if err != nil || got != "183.12.168.105:52480" {
		t.Fatalf("got %s: %v", got, err)
	}
	value := b[24:]
	wrongIP := net.IPv4(value[2]^0x21, value[3]^0x12, value[4]^0xa4, value[5]^0x42).String()
	wrongPort := binary.BigEndian.Uint16(value[6:8]) ^ 0x2112
	if wrongIP != "205.0.50.92" || wrongPort != 11577 {
		t.Fatal("old parser reproduction does not match notes")
	}
}
func TestBindingKeepsSocketAndLocalPort(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	before := client.LocalAddr().String()
	done := make(chan error, 1)
	go func() {
		server.SetDeadline(time.Now().Add(2 * time.Second))
		b := make([]byte, 64)
		n, peer, err := server.ReadFromUDP(b)
		if err != nil {
			done <- err
			return
		}
		if n != 20 {
			done <- errors.New("invalid STUN request size")
			return
		}
		_, err = server.WriteToUDP(bindingFixture(b[8:20], false), peer)
		done <- err
	}()
	got, err := binding(client, server.LocalAddr().String(), time.Second)
	if err != nil || got != "198.51.100.7:45678" {
		t.Fatalf("got %s: %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if client.LocalAddr().String() != before {
		t.Fatal("local port changed")
	}
	if _, err := client.WriteToUDP([]byte{1}, server.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal("STUN closed socket:", err)
	}
}
func TestLoginDescriptorFields(t *testing.T) {
	fs, err := fields(loginBody("0123456789abcdef0123456789abcdef", "unit-session", 1700000000))
	if err != nil {
		t.Fatal(err)
	}
	if textValue(fs, 8) != "unit-session" {
		t.Fatal("run_id is not field 8")
	}
	if len(textValue(fs, 6)) != 32 {
		t.Fatal("missing login signature")
	}
	for _, f := range fs {
		if f.number == 9 {
			nested, err := fields(f.data)
			if err != nil {
				t.Fatal(err)
			}
			if textValue(nested, 1) != "stun_include_ipv6" {
				t.Fatal("metas map entry incorrect")
			}
			return
		}
	}
	t.Fatal("missing metas field 9")
}

func TestLoginRequestsIPv6MetadataWhenEnabled(t *testing.T) {
	fs, err := fields(loginBodyWithIPv6("0123456789abcdef0123456789abcdef", "unit-session", 1700000000, true))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.number != 9 {
			continue
		}
		nested, err := fields(f.data)
		if err != nil {
			t.Fatal(err)
		}
		if textValue(nested, 1) != "stun_include_ipv6" || textValue(nested, 2) != "1" {
			t.Fatalf("metadata=%q:%q", textValue(nested, 1), textValue(nested, 2))
		}
		return
	}
	t.Fatal("missing metas field 9")
}

func TestCFBControlFraming(t *testing.T) {
	token := "token-for-unit-test"
	salt := "crypto"
	plain := append(uint64Bytes(4), wrap(11, nil)...)
	var wire bytes.Buffer
	client := newCFBControl(&wire, token, salt)
	if n, err := client.Write(plain); err != nil || n != len(plain) {
		t.Fatalf("write %d: %v", n, err)
	}
	if wire.Len() != 16+len(plain) {
		t.Fatalf("wire length %d", wire.Len())
	}
	serverKey := pbkdf2.Key([]byte(token), []byte(salt), 64, 16, sha1.New)
	block, err := aes.NewCipher(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	expected := make([]byte, len(plain))
	cipher.NewCFBDecrypter(block, wire.Bytes()[:16]).XORKeyStream(expected, wire.Bytes()[16:])
	if !bytes.Equal(expected, plain) {
		t.Fatalf("CFB plaintext %x, want %x", expected, plain)
	}
	response := append(uint64Bytes(4), wrap(12, nil)...)
	iv := make([]byte, 16)
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, len(response))
	cipher.NewCFBEncrypter(block, iv).XORKeyStream(encrypted, response)
	var incoming bytes.Buffer
	incoming.Write(iv)
	incoming.Write(encrypted)
	peer := newCFBControl(&incoming, token, salt)
	got := make([]byte, len(response))
	if _, err := io.ReadFull(peer, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, response) {
		t.Fatalf("decrypted %x, want %x", got, response)
	}
}
func uint64Bytes(n uint64) []byte { var b [8]byte; binary.BigEndian.PutUint64(b[:], n); return b[:] }
func FuzzWire(f *testing.F) {
	f.Add([]byte{8, 2, 26, 0})
	f.Add([]byte{8, 16, 138, 1, 0})
	f.Fuzz(func(t *testing.T, b []byte) { fields(b); unwrap(b); readFrame(bytes.NewReader(b)) })
}
