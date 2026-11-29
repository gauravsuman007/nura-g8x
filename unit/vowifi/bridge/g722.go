// ITU-T G.722 at 64 kbit/s: 16 kHz audio, one byte per two samples.
// GNOME Calls offers it as its only wideband SIP codec.
package main

var (
	g722WL   = [8]int{-60, -30, 58, 172, 334, 538, 1198, 3042}
	g722RL42 = [16]int{0, 7, 6, 5, 4, 3, 2, 1, 7, 6, 5, 4, 3, 2, 1, 0}
	g722ILB  = [32]int{2048, 2093, 2139, 2186, 2233, 2282, 2332, 2383, 2435, 2489, 2543, 2599, 2656, 2714, 2774, 2834,
		2896, 2960, 3025, 3091, 3158, 3228, 3298, 3371, 3444, 3520, 3597, 3676, 3756, 3838, 3922, 4008}
	g722WH  = [3]int{0, -214, 798}
	g722RH2 = [4]int{2, 1, 2, 1}
	g722QM2 = [4]int{-7408, -1616, 7408, 1616}
	g722QM4 = [16]int{0, -20456, -12896, -8968, -6288, -4240, -2584, -1200, 20456, 12896, 8968, 6288, 4240, 2584, 1200, 0}
	g722QM6 = [64]int{-136, -136, -136, -136, -24808, -21904, -19008, -16704, -14984, -13512, -12280, -11192, -10232, -9360, -8576, -7856,
		-7192, -6576, -6000, -5456, -4944, -4464, -4008, -3576, -3168, -2776, -2400, -2032, -1688, -1360, -1040, -728,
		24808, 21904, 19008, 16704, 14984, 13512, 12280, 11192, 10232, 9360, 8576, 7856, 7192, 6576, 6000, 5456,
		4944, 4464, 4008, 3576, 3168, 2776, 2400, 2032, 1688, 1360, 1040, 728, 432, 136, -432, -136}
	g722Q6 = [32]int{0, 35, 72, 110, 150, 190, 233, 276, 323, 370, 422, 473, 530, 587, 650, 714,
		786, 858, 940, 1023, 1121, 1219, 1339, 1458, 1612, 1765, 1980, 2195, 2557, 2919, 0, 0}
	g722ILN = [32]int{0, 63, 62, 31, 30, 29, 28, 27, 26, 25, 24, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 0}
	g722ILP = [32]int{0, 61, 60, 59, 58, 57, 56, 55, 54, 53, 52, 51, 50, 49, 48, 47, 46, 45, 44, 43, 42, 41, 40, 39, 38, 37, 36, 35, 34, 33, 32, 0}
	g722IHN = [3]int{0, 1, 0}
	g722IHP = [3]int{0, 3, 2}
	g722QMF = [12]int{3, -11, 12, 32, -210, 951, 3876, -805, 362, -156, 53, -11}
)

type g722Band struct {
	s, sz, nb, det int
	r, p, a        [3]int
	d, b           [7]int
}

type g722State struct {
	low, high g722Band
	x         [24]int
}

func newG722() *g722State {
	s := &g722State{}
	s.low.det, s.high.det = 32, 8
	return s
}

func sat16(v int) int { return min(max(v, -32768), 32767) }

// update is the adaptive predictor (blocks 4 of the recommendation).
func (b *g722Band) update(d int) {
	b.d[0] = d
	b.r[0] = sat16(b.s + d)
	b.p[0] = sat16(b.sz + d)

	sg0, sg1, sg2 := b.p[0]>>15, b.p[1]>>15, b.p[2]>>15
	wd1 := sat16(b.a[1] << 2)
	wd2 := wd1
	if sg0 == sg1 {
		wd2 = -wd1
	}
	wd2 = min(wd2, 32767)
	wd3 := -128
	if sg0 == sg2 {
		wd3 = 128
	}
	wd3 += (wd2 >> 7) + (b.a[2]*32512)>>15
	ap2 := min(max(wd3, -12288), 12288)

	wd1 = -192
	if sg0 == sg1 {
		wd1 = 192
	}
	ap1 := sat16(wd1 + (b.a[1]*32640)>>15)
	limit := sat16(15360 - ap2)
	ap1 = min(max(ap1, -limit), limit)

	wd1 = 128
	if d == 0 {
		wd1 = 0
	}
	var bp [7]int
	for i := 1; i < 7; i++ {
		wd2 = -wd1
		if b.d[i]>>15 == d>>15 {
			wd2 = wd1
		}
		bp[i] = sat16(wd2 + (b.b[i]*32640)>>15)
	}
	for i := 6; i > 0; i-- {
		b.d[i], b.b[i] = b.d[i-1], bp[i]
	}
	b.r[2], b.r[1] = b.r[1], b.r[0]
	b.p[2], b.p[1] = b.p[1], b.p[0]
	b.a[1], b.a[2] = ap1, ap2

	sp := sat16((b.a[1]*sat16(2*b.r[1]))>>15 + (b.a[2]*sat16(2*b.r[2]))>>15)
	sz := 0
	for i := 6; i > 0; i-- {
		sz += (b.b[i] * sat16(2*b.d[i])) >> 15
	}
	b.sz = sat16(sz)
	b.s = sat16(sp + b.sz)
}

// adapt updates the quantizer scale factor (blocks 3).
func (b *g722Band) adapt(weight, limit, shift int) {
	b.nb = min(max((b.nb*127)>>7+weight, 0), limit)
	wd1 := (b.nb >> 6) & 31
	wd2 := shift - (b.nb >> 11)
	var wd3 int
	if wd2 < 0 {
		wd3 = g722ILB[wd1] << -wd2
	} else {
		wd3 = g722ILB[wd1] >> wd2
	}
	b.det = wd3 << 2
}

// Encode appends one byte for every two samples of pcm.
func (s *g722State) Encode(dst []byte, pcm []int16) []byte {
	for j := 0; j+1 < len(pcm); j += 2 {
		copy(s.x[:], s.x[2:])
		s.x[22], s.x[23] = int(pcm[j]), int(pcm[j+1])
		sumOdd, sumEven := 0, 0
		for i := range 12 {
			sumOdd += s.x[2*i] * g722QMF[i]
			sumEven += s.x[2*i+1] * g722QMF[11-i]
		}
		xlow, xhigh := (sumEven+sumOdd)>>14, (sumEven-sumOdd)>>14

		el := sat16(xlow - s.low.s)
		wd := el
		if el < 0 {
			wd = -(el + 1)
		}
		i := 1
		for ; i < 30; i++ {
			if wd < (g722Q6[i]*s.low.det)>>12 {
				break
			}
		}
		ilow := g722ILP[i]
		if el < 0 {
			ilow = g722ILN[i]
		}
		ril := ilow >> 2
		dlow := (s.low.det * g722QM4[ril]) >> 15
		s.low.adapt(g722WL[g722RL42[ril]], 18432, 8)
		s.low.update(dlow)

		eh := sat16(xhigh - s.high.s)
		wd = eh
		if eh < 0 {
			wd = -(eh + 1)
		}
		mih := 1
		if wd >= (564*s.high.det)>>12 {
			mih = 2
		}
		ihigh := g722IHP[mih]
		if eh < 0 {
			ihigh = g722IHN[mih]
		}
		dhigh := (s.high.det * g722QM2[ihigh]) >> 15
		s.high.adapt(g722WH[g722RH2[ihigh]], 22528, 10)
		s.high.update(dhigh)

		dst = append(dst, byte(ihigh<<6|ilow))
	}
	return dst
}

// Decode appends two samples for every byte of data.
func (s *g722State) Decode(dst []int16, data []byte) []int16 {
	for _, code := range data {
		six, ihigh := int(code&0x3f), int(code>>6)
		rlow := min(max(s.low.s+(s.low.det*g722QM6[six])>>15, -16384), 16383)
		four := six >> 2
		dlow := (s.low.det * g722QM4[four]) >> 15
		s.low.adapt(g722WL[g722RL42[four]], 18432, 8)
		s.low.update(dlow)

		dhigh := (s.high.det * g722QM2[ihigh]) >> 15
		rhigh := min(max(dhigh+s.high.s, -16384), 16383)
		s.high.adapt(g722WH[g722RH2[ihigh]], 22528, 10)
		s.high.update(dhigh)

		copy(s.x[:], s.x[2:])
		s.x[22], s.x[23] = rlow+rhigh, rlow-rhigh
		out1, out2 := 0, 0
		for i := range 12 {
			out2 += s.x[2*i] * g722QMF[i]
			out1 += s.x[2*i+1] * g722QMF[11-i]
		}
		dst = append(dst, int16(sat16(out1>>11)), int16(sat16(out2>>11)))
	}
	return dst
}
