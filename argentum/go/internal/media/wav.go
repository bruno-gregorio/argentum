package media

import (
	"encoding/binary"
	"math"
)

// EncodeWAV16 wraps interleaved little-endian PCM16 samples into a standard RIFF/WAVE file.
func EncodeWAV16(pcmBytes []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	if channels <= 0 {
		channels = 2
	}
	dataLen := uint32(len(pcmBytes))
	out := make([]byte, 44+len(pcmBytes))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 36+dataLen)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16) // PCM fmt chunk size
	binary.LittleEndian.PutUint16(out[20:22], 1)  // PCM linear quantization
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	byteRate := uint32(sampleRate * channels * 2)
	binary.LittleEndian.PutUint32(out[28:32], byteRate)
	binary.LittleEndian.PutUint16(out[32:34], uint16(channels*2)) // block align
	binary.LittleEndian.PutUint16(out[34:36], 16)                 // bits per sample
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], dataLen)
	copy(out[44:], pcmBytes)
	return out
}

// wavStreamHeader is a WAV header for a live stream, whose length is unknown.
func wavStreamHeader(sampleRate, channels int) []byte {
	h := EncodeWAV16(nil, sampleRate, channels)
	binary.LittleEndian.PutUint32(h[4:8], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(h[40:44], 0xFFFFFFFF)
	return h
}

// GoertzelMagnitude computes the normalized DFT magnitude at targetHz over normalized [-1, 1] float samples.
// Ideal for verifying pure sine tones (e.g., 440 Hz / 880 Hz) in E2E tests without external DSP libraries.
func GoertzelMagnitude(samples []float64, sampleRate float64, targetHz float64) float64 {
	if len(samples) == 0 || sampleRate <= 0 || targetHz <= 0 {
		return 0
	}
	n := float64(len(samples))
	omega := 2.0 * math.Pi * targetHz / sampleRate
	coeff := 2.0 * math.Cos(omega)
	var q1, q2 float64
	for _, s := range samples {
		q0 := coeff*q1 - q2 + s
		q2 = q1
		q1 = q0
	}
	power := q1*q1 + q2*q2 - q1*q2*coeff
	if power < 0 {
		power = 0
	}
	return math.Sqrt(power) / (n / 2.0)
}

// PCM16MonoFromWAV extracts mono float64 samples in [-1, 1] from a PCM16 WAV payload.
func PCM16MonoFromWAV(wavBytes []byte) ([]float64, int) {
	if len(wavBytes) < 44 || string(wavBytes[0:4]) != "RIFF" || string(wavBytes[8:12]) != "WAVE" {
		return nil, 0
	}
	channels := int(binary.LittleEndian.Uint16(wavBytes[22:24]))
	sampleRate := int(binary.LittleEndian.Uint32(wavBytes[24:28]))
	if channels <= 0 {
		channels = 1
	}
	pcm := wavBytes[44:]
	frameBytes := channels * 2
	nFrames := len(pcm) / frameBytes
	out := make([]float64, nFrames)
	for i := 0; i < nFrames; i++ {
		var sum float64
		for c := 0; c < channels; c++ {
			off := i*frameBytes + c*2
			v := int16(binary.LittleEndian.Uint16(pcm[off : off+2]))
			sum += float64(v) / 32768.0
		}
		out[i] = sum / float64(channels)
	}
	return out, sampleRate
}

// PCM16RMS returns the root-mean-square amplitude in [0, 1] of PCM16 bytes.
func PCM16RMS(pcmBytes []byte) float64 {
	n := len(pcmBytes) / 2
	if n == 0 {
		return 0
	}
	var sumSq float64
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(pcmBytes[i*2:i*2+2]))) / 32768.0
		sumSq += v * v
	}
	return math.Sqrt(sumSq / float64(n))
}
