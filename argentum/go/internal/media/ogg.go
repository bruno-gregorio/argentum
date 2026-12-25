package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync"
)

var oggCRCTable = func() [256]uint32 {
	var table [256]uint32
	for i := 0; i < 256; i++ {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if (r & 0x80000000) != 0 {
				r = (r << 1) ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		table[i] = r
	}
	return table
}()

func oggCRC(data []byte) uint32 {
	var crc uint32
	for _, b := range data {
		crc = (crc << 8) ^ oggCRCTable[((crc>>24)&0xFF)^uint32(b)]
	}
	return crc
}

// OggOpusWriter frames Opus packets into an RFC 7845 Ogg/Opus byte stream.
type OggOpusWriter struct {
	mu          sync.Mutex
	w           io.Writer
	serial      uint32
	seq         uint32
	granulePos  uint64
	headerWrote bool
}

// NewOggOpusWriter creates a streaming RFC 7845 Ogg/Opus writer.
func NewOggOpusWriter(w io.Writer, serial uint32) *OggOpusWriter {
	if serial == 0 {
		serial = 0x4152474D // "ARGM"
	}
	return &OggOpusWriter{
		w:      w,
		serial: serial,
	}
}

// WriteHeaders writes the mandatory OpusHead and OpusTags Ogg pages.
func (o *OggOpusWriter) WriteHeaders(sampleRate uint32, channels uint8) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.headerWrote {
		return nil
	}
	if sampleRate == 0 {
		sampleRate = 48000
	}
	if channels == 0 {
		channels = 2
	}

	// OpusHead (19 bytes for channel mapping family 0).
	var head bytes.Buffer
	head.WriteString("OpusHead")
	head.WriteByte(1) // version
	head.WriteByte(channels)
	_ = binary.Write(&head, binary.LittleEndian, uint16(312)) // pre-skip (6.5ms @ 48kHz)
	_ = binary.Write(&head, binary.LittleEndian, sampleRate)
	_ = binary.Write(&head, binary.LittleEndian, int16(0)) // output gain
	head.WriteByte(0)                                      // mapping family 0

	if err := o.writePageLocked(0x02, 0, head.Bytes()); err != nil {
		return err
	}

	// OpusTags.
	vendor := []byte("ArgentumMCP")
	var tags bytes.Buffer
	tags.WriteString("OpusTags")
	_ = binary.Write(&tags, binary.LittleEndian, uint32(len(vendor)))
	tags.Write(vendor)
	_ = binary.Write(&tags, binary.LittleEndian, uint32(0)) // user comment list len

	if err := o.writePageLocked(0x00, 0, tags.Bytes()); err != nil {
		return err
	}
	o.headerWrote = true
	return nil
}

// WritePacket writes one Opus packet, advancing the Ogg granule position by samples48k (typically 960 for 20ms).
func (o *OggOpusWriter) WritePacket(opusPacket []byte, samples48k uint64, eos bool) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.headerWrote {
		return errors.New("OggOpusWriter: WriteHeaders must be called before WritePacket")
	}
	if samples48k == 0 {
		samples48k = 960
	}
	o.granulePos += samples48k
	var headerType byte
	if eos {
		headerType = 0x04
	}
	return o.writePageLocked(headerType, o.granulePos, opusPacket)
}

func (o *OggOpusWriter) writePageLocked(headerType byte, granule uint64, payload []byte) error {
	// Lacing table: 255-byte segments plus final remainder (<255).
	nSegs := (len(payload) / 255) + 1
	if nSegs > 255 {
		return errors.New("ogg page payload exceeds 65025 bytes")
	}
	lacing := make([]byte, nSegs)
	rem := len(payload)
	for i := 0; i < nSegs-1; i++ {
		lacing[i] = 255
		rem -= 255
	}
	lacing[nSegs-1] = byte(rem)

	page := make([]byte, 27+nSegs+len(payload))
	copy(page[0:4], "OggS")
	page[4] = 0 // stream structure version
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:14], granule)
	binary.LittleEndian.PutUint32(page[14:18], o.serial)
	binary.LittleEndian.PutUint32(page[18:22], o.seq)
	o.seq++
	// CRC at [22:26] stays 0 while computing.
	page[26] = byte(nSegs)
	copy(page[27:27+nSegs], lacing)
	copy(page[27+nSegs:], payload)

	crc := oggCRC(page)
	binary.LittleEndian.PutUint32(page[22:26], crc)

	for len(page) > 0 {
		n, err := o.w.Write(page)
		if err != nil {
			return err
		}
		page = page[n:]
	}
	return nil
}
