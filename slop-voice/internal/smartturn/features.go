package smartturn

import (
	"math"
	"math/cmplx"
	"sync"
)

// The model hears speech as Whisper does: a log-mel spectrogram, 100 frames a
// second in 80 bands.
const (
	sampleRate = 16000
	window     = 400
	hop        = 160
	bands      = 80
	bins       = window/2 + 1
	seconds    = 8
	samples    = seconds * sampleRate
	frames     = samples / hop
)

// spectrogram has what each frame is worked out with, which never changes.
type spectrogram struct {
	hann  [window]float64
	roots [window]complex128
	// filters are the bands' weights, from the first bin that has any.
	filters [bands]struct {
		from    int
		weights []float64
	}
}

var shared = sync.OnceValue(newSpectrogram)

func newSpectrogram() *spectrogram {
	s := &spectrogram{}
	for i := range window {
		turn := 2 * math.Pi * float64(i) / window
		s.hann[i] = 0.5 - 0.5*math.Cos(turn)
		s.roots[i] = cmplx.Exp(complex(0, -turn))
	}
	// Slaney's mel scale and area, as Whisper was trained with.
	top := mel(sampleRate / 2)
	edge := func(i int) float64 { return hertz(top * float64(i) / (bands + 1)) }
	for b := range bands {
		low, mid, high := edge(b), edge(b+1), edge(b+2)
		f := &s.filters[b]
		for bin := range bins {
			at := float64(bin) * sampleRate / window
			weight := min((at-low)/(mid-low), (high-at)/(high-mid))
			if weight <= 0 {
				if len(f.weights) > 0 {
					break
				}
				continue
			}
			if len(f.weights) == 0 {
				f.from = bin
			}
			f.weights = append(f.weights, weight*2/(high-low))
		}
	}
	return s
}

const (
	linearTo = 1000.0
	perMel   = 200.0 / 3
)

var logStep = math.Log(6.4) / 27

func mel(hz float64) float64 {
	if hz < linearTo {
		return hz / perMel
	}
	return linearTo/perMel + math.Log(hz/linearTo)/logStep
}

func hertz(mel float64) float64 {
	if mel < linearTo/perMel {
		return mel * perMel
	}
	return linearTo * math.Exp(logStep*(mel-linearTo/perMel))
}

// features is audio as the model's input, a row for each band. audio is
// exactly as long as the model hears, and is changed.
func (s *spectrogram) features(audio []float64) []float32 {
	normalise(audio)
	power := make([]float64, bands*frames)
	var in, out [window]complex128
	var first, second [bins]float64
	// Two real frames go through one complex transform.
	for frame := 0; frame < frames; frame += 2 {
		for i := range window {
			in[i] = complex(at(audio, frame*hop+i-window/2)*s.hann[i], at(audio, (frame+1)*hop+i-window/2)*s.hann[i])
		}
		s.transform(out[:], in[:], 1)
		for bin := range bins {
			a, b := out[bin], cmplx.Conj(out[(window-bin)%window])
			first[bin], second[bin] = square(a+b)/4, square(a-b)/4
		}
		s.band(power, frame, &first)
		s.band(power, frame+1, &second)
	}
	clear(in[:])
	loudest := math.Inf(-1)
	for i, p := range power {
		power[i] = math.Log10(max(p, 1e-10))
		loudest = max(loudest, power[i])
	}
	made := make([]float32, len(power))
	for i, p := range power {
		made[i] = float32((max(p, loudest-8) + 4) / 4)
	}
	clear(power)
	return made
}

func (s *spectrogram) band(power []float64, frame int, spectrum *[bins]float64) {
	for b := range s.filters {
		f := &s.filters[b]
		sum := 0.0
		for i, weight := range f.weights {
			sum += weight * spectrum[f.from+i]
		}
		power[b*frames+frame] = sum
	}
}

func square(c complex128) float64 { return real(c)*real(c) + imag(c)*imag(c) }

// at mirrors the audio at its ends.
func at(audio []float64, i int) float64 {
	if i < 0 {
		i = -i
	}
	if i >= len(audio) {
		i = 2*(len(audio)-1) - i
	}
	return audio[i]
}

func normalise(audio []float64) {
	var mean, variance float64
	for _, a := range audio {
		mean += a
	}
	mean /= float64(len(audio))
	for _, a := range audio {
		variance += (a - mean) * (a - mean)
	}
	scale := 1 / math.Sqrt(variance/float64(len(audio))+1e-7)
	for i := range audio {
		audio[i] = (audio[i] - mean) * scale
	}
}

// transform is the Fourier transform of every step-th of in, by the factors
// of its length, 2 and 5.
func (s *spectrogram) transform(out, in []complex128, step int) {
	n := len(out)
	if n == 1 {
		out[0] = in[0]
		return
	}
	parts := 2
	if n%2 != 0 {
		parts = 5
	}
	size := n / parts
	for p := range parts {
		s.transform(out[p*size:(p+1)*size], in[p*step:], step*parts)
	}
	var was [5]complex128
	for k := range size {
		for p := range parts {
			was[p] = out[p*size+k]
		}
		for q := range parts {
			at, sum := k+q*size, was[0]
			for p := 1; p < parts; p++ {
				sum += was[p] * s.roots[at*p*step%window]
			}
			out[at] = sum
		}
	}
}
