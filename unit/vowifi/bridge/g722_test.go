package main

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func ffmpeg(t *testing.T, in []byte, inArgs, outArgs []string) []byte {
	t.Helper()
	d := t.TempDir()
	src, dst := filepath.Join(d, "in"), filepath.Join(d, "out")
	if err := os.WriteFile(src, in, 0o600); err != nil {
		t.Fatal(err)
	}
	args := append(append(append([]string{"-loglevel", "error"}, inArgs...), "-i", src), outArgs...)
	if out, err := exec.Command("ffmpeg", append(args, dst)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func samples(b []byte) []int16 {
	p := make([]int16, len(b)/2)
	for i := range p {
		p[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return p
}

func raw(p []int16) []byte {
	var b []byte
	for _, s := range p {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	return b
}

// ffmpeg's G.722 codec is the reference, in both directions.
func TestG722AgainstFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	pcm := make([]int16, 32000)
	r := rand.New(rand.NewSource(1))
	for i := range pcm {
		x := float64(i) / 16000
		v := 9000*math.Sin(2*math.Pi*440*x) + 4000*math.Sin(2*math.Pi*5200*x) + float64(r.Intn(1000)-500)
		if i > 24000 {
			v *= 3.5 // clipping
		}
		pcm[i] = int16(max(min(v, 32767), -32768))
	}
	pcmFmt := []string{"-f", "s16le", "-ar", "16000", "-ac", "1"}
	theirs := ffmpeg(t, raw(pcm), pcmFmt, []string{"-c:a", "g722", "-f", "g722"})
	mine := newG722().Encode(nil, pcm)
	if len(mine) != len(theirs) {
		t.Fatalf("encoded %d bytes, ffmpeg %d", len(mine), len(theirs))
	}
	diff := 0
	for i := range mine {
		if mine[i] != theirs[i] {
			diff++
		}
	}
	t.Logf("encoder: %d of %d bytes differ", diff, len(mine))
	want := samples(ffmpeg(t, theirs, []string{"-f", "g722"}, []string{"-f", "s16le"}))
	got := newG722().Decode(nil, theirs)
	worst := 0
	for i := range min(len(got), len(want)) {
		worst = max(worst, int(math.Abs(float64(int(got[i])-int(want[i])))))
	}
	t.Logf("decoder: %d/%d samples, largest difference %d", len(got), len(want), worst)
	if diff != 0 || worst != 0 || len(got) != len(want) {
		t.Fail()
	}
}
