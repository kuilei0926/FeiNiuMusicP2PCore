package fnp2p

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

func keepControl(ctx context.Context, s quic.Stream, rw io.ReadWriter, runID string, udp, udp6 *net.UDPConn, mapped, mapped6 string, assisted []string, timeout time.Duration, r *report) <-chan error {
	result := make(chan error, 1)
	type frame struct {
		kind int
		body []byte
		err  error
	}
	frames := make(chan frame, 1)
	go func() {
		for {
			kind, body, err := readFrame(rw)
			select {
			case frames <- frame{kind, body, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		fail := func(err error) {
			select {
			case result <- err:
			default:
			}
		}
		send := func() error {
			_ = s.SetWriteDeadline(time.Now().Add(timeout))
			return writeFrame(rw, 11, uintField(2, uint64(time.Now().Unix()*31)))
		}
		if err := send(); err != nil {
			fail(err)
			return
		}
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		lastPong := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if time.Since(lastPong) > 65*time.Second {
					fail(fmt.Errorf("coordinator heartbeat timed out"))
					return
				}
				if err := send(); err != nil {
					fail(err)
					return
				}
			case frame := <-frames:
				if frame.err != nil {
					fail(fmt.Errorf("control read: %w", frame.err))
					return
				}
				fs, err := fields(frame.body)
				if err != nil {
					fail(err)
					return
				}
				if frame.kind == 12 {
					if message := textValue(fs, 1); message != "" {
						fail(fmt.Errorf("heartbeat rejected: %s", message))
						return
					}
					lastPong = time.Now()
					r.add("heartbeat", map[string]any{"pong": true})
					continue
				}
				if frame.kind == 19 {
					eventName := textValue(fs, 1)
					for _, f := range fs {
						if f.number != 2 || f.wire != 2 {
							continue
						}
						var payload map[string]any
						if json.Unmarshal(f.data, &payload) != nil {
							continue
						}
						if eventName == "NatHoleNatProbeExecute" {
							_ = s.SetWriteDeadline(time.Now().Add(timeout))
							if err := answerNatProbe(rw, udp, udp6, payload, runID, mapped, mapped6, assisted, timeout, r); err != nil {
								fail(err)
								return
							}
						}
						r.add("control_msg", map[string]any{"event": eventName, "bodyJSON": payload})
					}
				}
			}
		}
	}()
	return result
}
