package fnp2p

import (
	"bytes"
	"testing"
)

func TestSIDDatagramEncoding(t *testing.T) {
	body := append(stringField(1, "transaction"), stringField(2, "sid")...)
	body = append(body, stringField(4, "00000000")...)
	packet, err := sidPacket(body, "auth-key", "trim-connect-client")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decodeDatagram(packet, "auth-key", "trim-connect-client")
	if err != nil {
		t.Fatal(err)
	}
	typ, got, err := readFrame(bytes.NewReader(plain))
	if err != nil || typ != 17 || !bytes.Equal(got, body) {
		t.Fatalf("type=%d body=%x err=%v", typ, got, err)
	}
}

func TestPunchSkipsIPv6CandidatesOnIPv4Socket(t *testing.T) {
	_, err := punch(nil, "udp4", "sid", "key", "salt", []string{"[2001:db8::1]:3478"}, nil, 0, 0, false, &report{})
	if err == nil || err.Error() != "no UDP candidates" {
		t.Fatalf("err=%v, want no UDP candidates", err)
	}
}

func TestPunchSkipsIPv4CandidatesOnIPv6Socket(t *testing.T) {
	_, err := punch(nil, "udp6", "sid", "key", "salt", []string{"192.0.2.1:3478"}, nil, 0, 0, false, &report{})
	if err == nil || err.Error() != "no UDP candidates" {
		t.Fatalf("err=%v, want no UDP candidates", err)
	}
}
