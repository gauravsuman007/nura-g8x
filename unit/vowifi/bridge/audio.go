// Audio between GNOME Calls (G.722 over loopback RTP) and the carrier (AMR-WB, AMR or PCMU).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"

	imsvoice "github.com/damonto/ims-go/ims/voice"
	"github.com/damonto/ims-go/ims/voice/codec/amr/amrnb"
	"github.com/damonto/ims-go/ims/voice/codec/amr/amrwb"
	"github.com/damonto/ims-go/ims/voice/codec/pcmu"
)

const g722PayloadType = 9

type voiceCodec struct {
	rate   int
	encode func(pcm []int16) ([]byte, error) // one 20 ms frame to an RTP payload
	decode func(payload []byte) ([]int16, error)
}

// carrierCodec builds the codec for one direction of the negotiated carrier media.
func carrierCodec(m imsvoice.NegotiatedMedia) (*voiceCodec, error) {
	amrPayload := imsvoice.AMRPayloadCodec{Media: m}
	pack := func(frameType int, data []byte) ([]byte, error) {
		return amrPayload.Marshal(imsvoice.AMRPayload{CMR: imsvoice.AMRNoModeRequest,
			Frames: []imsvoice.AMRFrame{{FrameType: frameType, Quality: true, Data: data}}})
	}
	unpack := func(payload []byte, frame func(imsvoice.AMRFrame) ([]int16, error)) ([]int16, error) {
		p, err := amrPayload.Unmarshal(payload)
		if err != nil {
			return nil, err
		}
		var pcm []int16
		for _, f := range p.Frames {
			out, err := frame(f)
			if err != nil {
				return nil, err
			}
			pcm = append(pcm, out...)
		}
		return pcm, nil
	}
	switch m.Codec {
	case imsvoice.CodecAMRWB:
		enc, err := amrwb.NewEncoder(amrwb.Config{Mode: amrwb.Mode(2)}) // 12.65 kbit/s
		if err != nil {
			return nil, err
		}
		dec := amrwb.NewDecoder()
		return &voiceCodec{16000,
			func(pcm []int16) ([]byte, error) {
				f, err := enc.Encode(nil, pcm)
				if err != nil {
					return nil, err
				}
				return pack(int(f.Mode), f.Data)
			},
			func(payload []byte) ([]int16, error) {
				return unpack(payload, func(f imsvoice.AMRFrame) ([]int16, error) {
					if f.FrameType > 9 {
						return dec.DecodeLost(nil)
					}
					return dec.Decode(nil, amrwb.Frame{Mode: amrwb.Mode(f.FrameType), Quality: f.Quality, Data: f.Data})
				})
			}}, nil
	case imsvoice.CodecAMR:
		enc, err := amrnb.NewEncoder(amrnb.Config{Mode: amrnb.Mode(7)}) // 12.2 kbit/s
		if err != nil {
			return nil, err
		}
		dec := amrnb.NewDecoder()
		return &voiceCodec{8000,
			func(pcm []int16) ([]byte, error) {
				f, err := enc.Encode(nil, pcm)
				if err != nil {
					return nil, err
				}
				return pack(int(f.Mode), f.Data)
			},
			func(payload []byte) ([]int16, error) {
				return unpack(payload, func(f imsvoice.AMRFrame) ([]int16, error) {
					if f.FrameType > 8 {
						return dec.DecodeLost(nil)
					}
					return dec.Decode(nil, amrnb.Frame{Mode: amrnb.Mode(f.FrameType), Quality: f.Quality, Data: f.Data})
				})
			}}, nil
	case imsvoice.CodecPCMU:
		return &voiceCodec{8000,
			func(pcm []int16) ([]byte, error) { return pcmu.AppendEncode(nil, pcm), nil },
			func(payload []byte) ([]int16, error) { return pcmu.AppendDecode(nil, payload), nil }}, nil
	}
	return nil, fmt.Errorf("no audio support for codec %s", m.Codec)
}

// halve and double convert between 16 kHz and 8 kHz for narrowband carriers.
func halve(p []int16) []int16 {
	out := make([]int16, len(p)/2)
	for i := range out {
		out[i] = int16((int(p[2*i]) + int(p[2*i+1])) / 2)
	}
	return out
}

func double(p []int16, last *int16) []int16 {
	out := make([]int16, 0, 2*len(p))
	for _, s := range p {
		out = append(out, int16((int(*last)+int(s))/2), s)
		*last = s
	}
	return out
}

// bridge moves audio both ways until ctx ends. local receives from and sends to Calls.
func bridge(ctx context.Context, call *imsvoice.Call, local *net.UDPConn, peer *net.UDPAddr) error {
	m := call.Media()
	send := m
	if m.RemoteFormat.Codec != "" {
		send.AudioFormat = m.RemoteFormat
	}
	slog.Info("call audio", "codec", m.Codec)
	up, err := carrierCodec(send)
	if err != nil {
		return err
	}
	down, err := carrierCodec(m)
	if err != nil {
		return err
	}

	go func() { // microphone: Calls to carrier
		dec := newG722()
		var pending []int16
		buf := make([]byte, 2048)
		seq, ts, ssrc, first := uint16(rand.Uint32()), rand.Uint32(), rand.Uint32(), true
		for ctx.Err() == nil {
			n, from, err := local.ReadFromUDP(buf)
			if err != nil {
				return
			}
			var pkt imsvoice.RTPPacket
			if !isOwnAddress(from.IP) || from.Port != peer.Port || pkt.UnmarshalBinary(buf[:n]) != nil || pkt.PayloadType != g722PayloadType {
				continue // RTCP and strangers
			}
			pcm := dec.Decode(nil, pkt.Payload)
			if up.rate == 8000 {
				pcm = halve(pcm)
			}
			pending = append(pending, pcm...)
			frame := up.rate / 50
			for len(pending) >= frame {
				payload, err := up.encode(pending[:frame])
				pending = pending[frame:]
				if err != nil {
					slog.Warn("encode", "err", err)
					continue
				}
				data, err := (imsvoice.RTPPacket{PayloadType: send.PayloadType, SequenceNumber: seq, Timestamp: ts, SSRC: ssrc, Marker: first, Payload: payload}).MarshalBinary()
				if err == nil {
					err = call.WriteRTP(ctx, data)
				}
				if err != nil {
					if ctx.Err() == nil {
						slog.Warn("send to carrier", "err", err)
					}
					return
				}
				seq, ts, first = seq+1, ts+uint32(frame), false
			}
		}
	}()

	// earpiece: carrier to Calls. G.722's RTP clock is 8 kHz.
	enc := newG722()
	var last int16
	var seq uint16
	ssrc := rand.Uint32()
	for {
		data, _, err := call.ReadRTP(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("receive from carrier: %w", err)
		}
		var pkt imsvoice.RTPPacket
		if pkt.UnmarshalBinary(data) != nil || pkt.PayloadType != m.PayloadType {
			continue // telephone-event and others
		}
		pcm, err := down.decode(pkt.Payload)
		if err != nil {
			slog.Warn("decode", "err", err)
			continue
		}
		ts := pkt.Timestamp
		if down.rate == 8000 {
			pcm = double(pcm, &last)
		} else {
			ts /= 2
		}
		out, err := (imsvoice.RTPPacket{PayloadType: g722PayloadType, SequenceNumber: seq, Timestamp: ts, SSRC: ssrc, Marker: seq == 0, Payload: enc.Encode(nil, pcm)}).MarshalBinary()
		if err != nil {
			return err
		}
		seq++
		if _, err := local.WriteToUDP(out, peer); err != nil && ctx.Err() == nil {
			slog.Warn("send to Calls", "err", err)
		}
	}
}
