package geoip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
)

var metadataMarker = []byte("\xab\xcd\xefMaxMind.com")

// Record holds extracted geolocation fields from a MaxMind DB city/country lookup.
type Record struct {
	CountryCode      string
	Timezone         string
	Latitude         float64
	Longitude        float64
	AccuracyRadiusKm int
	Found            bool
}

// DB represents an in-memory MaxMind DB v2.0 reader.
type DB struct {
	data             []byte
	nodeCount        uint32
	recordSize       uint16
	ipVersion        uint16
	nodeByteSize     uint32
	dataSectionStart uint32
}

// Open reads and parses an .mmdb file from disk.
func Open(path string) (*DB, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mmdb %s: %w", path, err)
	}
	return FromBytes(raw)
}

// FromBytes parses a MaxMind DB v2.0 image from raw bytes.
func FromBytes(data []byte) (*DB, error) {
	if len(data) < len(metadataMarker) {
		return nil, errors.New("mmdb buffer too small")
	}

	searchStart := 0
	if len(data) > 128*1024 {
		searchStart = len(data) - 128*1024
	}
	relIdx := bytes.LastIndex(data[searchStart:], metadataMarker)
	if relIdx < 0 {
		return nil, errors.New("mmdb metadata marker not found")
	}
	metaStart := searchStart + relIdx + len(metadataMarker)

	metaVal, _, err := decodeValue(data[metaStart:], 0, 0)
	if err != nil {
		return nil, fmt.Errorf("decode mmdb metadata: %w", err)
	}
	metaMap, ok := metaVal.(map[string]any)
	if !ok {
		return nil, errors.New("mmdb metadata is not a map")
	}

	majorVer, _ := asUint64(metaMap["binary_format_major_version"])
	if majorVer != 2 {
		return nil, fmt.Errorf("unsupported mmdb binary format version %d", majorVer)
	}
	nodeCountU, ok1 := asUint64(metaMap["node_count"])
	recSizeU, ok2 := asUint64(metaMap["record_size"])
	ipVerU, ok3 := asUint64(metaMap["ip_version"])
	if !ok1 || !ok2 || !ok3 || nodeCountU == 0 {
		return nil, errors.New("mmdb metadata missing required node_count/record_size/ip_version")
	}
	if recSizeU != 24 && recSizeU != 28 && recSizeU != 32 {
		return nil, fmt.Errorf("unsupported mmdb record_size %d", recSizeU)
	}
	if ipVerU != 4 && ipVerU != 6 {
		return nil, fmt.Errorf("unsupported mmdb ip_version %d", ipVerU)
	}

	nodeCount := uint32(nodeCountU)
	recordSize := uint16(recSizeU)
	nodeByteSize := uint32(recordSize*2) / 8
	treeSize := nodeCount * nodeByteSize
	dataSectionStart := treeSize + 16
	if uint64(dataSectionStart) > uint64(metaStart-len(metadataMarker)) {
		return nil, errors.New("mmdb tree/separator overlaps metadata")
	}

	return &DB{
		data:             data,
		nodeCount:        nodeCount,
		recordSize:       recordSize,
		ipVersion:        uint16(ipVerU),
		nodeByteSize:     nodeByteSize,
		dataSectionStart: dataSectionStart,
	}, nil
}

// Lookup resolves geolocation and timezone metadata for ip.
func (db *DB) Lookup(ip net.IP) (Record, error) {
	if db == nil {
		return Record{}, errors.New("nil mmdb database")
	}
	if ip == nil {
		return Record{}, errors.New("nil IP address")
	}

	var addrBytes []byte
	var prefixZeroBits int
	if db.ipVersion == 4 {
		ip4 := ip.To4()
		if ip4 == nil {
			return Record{}, fmt.Errorf("cannot look up IPv6 address %s in IPv4 database", ip)
		}
		addrBytes = ip4
	} else {
		if ip4 := ip.To4(); ip4 != nil {
			addrBytes = ip4
			prefixZeroBits = 96
		} else {
			ip16 := ip.To16()
			if ip16 == nil {
				return Record{}, fmt.Errorf("invalid IP address %q", ip.String())
			}
			addrBytes = ip16
		}
	}

	var node uint32
	for i := 0; i < prefixZeroBits && node < db.nodeCount; i++ {
		var err error
		node, err = db.readNode(node, 0)
		if err != nil {
			return Record{}, err
		}
	}
	totalBits := len(addrBytes) * 8
	for i := 0; i < totalBits && node < db.nodeCount; i++ {
		bit := (addrBytes[i>>3] >> (7 - uint(i&7))) & 1
		var err error
		node, err = db.readNode(node, bit)
		if err != nil {
			return Record{}, err
		}
	}

	if node == db.nodeCount {
		return Record{Found: false}, nil
	}
	if node < db.nodeCount {
		return Record{}, errors.New("mmdb traversal terminated inside search tree")
	}

	dataOffset := node - db.nodeCount - 16
	if uint64(db.dataSectionStart)+uint64(dataOffset) >= uint64(len(db.data)) {
		return Record{}, errors.New("mmdb record offset out of bounds")
	}

	val, _, err := decodeValue(db.data[db.dataSectionStart:], int(dataOffset), 0)
	if err != nil {
		return Record{}, fmt.Errorf("decode mmdb record: %w", err)
	}
	m, ok := val.(map[string]any)
	if !ok {
		return Record{}, errors.New("mmdb record is not a map")
	}

	rec := Record{Found: true}
	if country, ok := m["country"].(map[string]any); ok {
		if iso, ok := country["iso_code"].(string); ok {
			rec.CountryCode = iso
		}
	} else if regCountry, ok := m["registered_country"].(map[string]any); ok {
		if iso, ok := regCountry["iso_code"].(string); ok {
			rec.CountryCode = iso
		}
	}
	if loc, ok := m["location"].(map[string]any); ok {
		if tz, ok := loc["time_zone"].(string); ok {
			rec.Timezone = tz
		}
		if lat, ok := asFloat64(loc["latitude"]); ok {
			rec.Latitude = lat
		}
		if lon, ok := asFloat64(loc["longitude"]); ok {
			rec.Longitude = lon
		}
		if acc, ok := asUint64(loc["accuracy_radius"]); ok {
			rec.AccuracyRadiusKm = int(acc)
		}
	}
	return rec, nil
}

func (db *DB) readNode(node uint32, bit uint8) (uint32, error) {
	off := uint64(node) * uint64(db.nodeByteSize)
	if off+uint64(db.nodeByteSize) > uint64(len(db.data)) {
		return 0, errors.New("mmdb node read out of bounds")
	}
	b := db.data[off : off+uint64(db.nodeByteSize)]
	switch db.recordSize {
	case 24:
		if bit == 0 {
			return uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2]), nil
		}
		return uint32(b[3])<<16 | uint32(b[4])<<8 | uint32(b[5]), nil
	case 28:
		if bit == 0 {
			return uint32(b[3]>>4)<<24 | uint32(b[0])<<16 | uint32(b[1])<<8 | uint32(b[2]), nil
		}
		return uint32(b[3]&0x0f)<<24 | uint32(b[4])<<16 | uint32(b[5])<<8 | uint32(b[6]), nil
	case 32:
		if bit == 0 {
			return binary.BigEndian.Uint32(b[0:4]), nil
		}
		return binary.BigEndian.Uint32(b[4:8]), nil
	default:
		return 0, fmt.Errorf("unsupported record size %d", db.recordSize)
	}
}

const (
	mmdbTypeExtended = 0
	mmdbTypePointer  = 1
	mmdbTypeString   = 2
	mmdbTypeDouble   = 3
	mmdbTypeBytes    = 4
	mmdbTypeUint16   = 5
	mmdbTypeUint32   = 6
	mmdbTypeMap      = 7
	mmdbTypeInt32    = 8
	mmdbTypeUint64   = 9
	mmdbTypeUint128  = 10
	mmdbTypeArray    = 11
	mmdbTypeCache    = 12
	mmdbTypeEnd      = 13
	mmdbTypeBool     = 14
	mmdbTypeFloat    = 15
)

func decodeValue(buf []byte, off int, depth int) (any, int, error) {
	if depth > 32 {
		return nil, 0, errors.New("mmdb pointer recursion limit exceeded")
	}
	if off < 0 || off >= len(buf) {
		return nil, 0, errors.New("mmdb decode offset out of bounds")
	}

	ctrl := buf[off]
	off++
	typeNum := int(ctrl >> 5)
	if typeNum == mmdbTypeExtended {
		if off >= len(buf) {
			return nil, 0, errors.New("mmdb truncated extended type")
		}
		typeNum = int(buf[off]) + 7
		off++
	}

	if typeNum == mmdbTypePointer {
		ptrSize := (ctrl >> 3) & 0x03
		valBits := uint32(ctrl & 0x07)
		var ptr uint32
		switch ptrSize {
		case 0:
			if off >= len(buf) {
				return nil, 0, errors.New("mmdb truncated pointer(0)")
			}
			ptr = (valBits << 8) | uint32(buf[off])
			off++
		case 1:
			if off+1 >= len(buf) {
				return nil, 0, errors.New("mmdb truncated pointer(1)")
			}
			ptr = ((valBits << 16) | uint32(binary.BigEndian.Uint16(buf[off:off+2]))) + 2048
			off += 2
		case 2:
			if off+2 >= len(buf) {
				return nil, 0, errors.New("mmdb truncated pointer(2)")
			}
			ptr = ((valBits << 24) | uint32(buf[off])<<16 | uint32(buf[off+1])<<8 | uint32(buf[off+2])) + 526336
			off += 3
		case 3:
			if off+3 >= len(buf) {
				return nil, 0, errors.New("mmdb truncated pointer(3)")
			}
			ptr = binary.BigEndian.Uint32(buf[off : off+4])
			off += 4
		}
		val, _, err := decodeValue(buf, int(ptr), depth+1)
		if err != nil {
			return nil, 0, err
		}
		return val, off, nil
	}

	if typeNum == mmdbTypeBool {
		return (ctrl & 0x1f) != 0, off, nil
	}
	if typeNum == mmdbTypeCache || typeNum == mmdbTypeEnd {
		return nil, off, nil
	}

	size := int(ctrl & 0x1f)
	switch size {
	case 29:
		if off >= len(buf) {
			return nil, 0, errors.New("mmdb truncated size(29)")
		}
		size = 29 + int(buf[off])
		off++
	case 30:
		if off+1 >= len(buf) {
			return nil, 0, errors.New("mmdb truncated size(30)")
		}
		size = 285 + int(binary.BigEndian.Uint16(buf[off:off+2]))
		off += 2
	case 31:
		if off+2 >= len(buf) {
			return nil, 0, errors.New("mmdb truncated size(31)")
		}
		size = 65821 + (int(buf[off])<<16 | int(buf[off+1])<<8 | int(buf[off+2]))
		off += 3
	}

	switch typeNum {
	case mmdbTypeString:
		if off+size > len(buf) {
			return nil, 0, errors.New("mmdb string out of bounds")
		}
		return string(buf[off : off+size]), off + size, nil
	case mmdbTypeBytes:
		if off+size > len(buf) {
			return nil, 0, errors.New("mmdb bytes out of bounds")
		}
		out := make([]byte, size)
		copy(out, buf[off:off+size])
		return out, off + size, nil
	case mmdbTypeDouble:
		if size != 8 || off+8 > len(buf) {
			return nil, 0, errors.New("mmdb invalid double")
		}
		bits := binary.BigEndian.Uint64(buf[off : off+8])
		return math.Float64frombits(bits), off + 8, nil
	case mmdbTypeFloat:
		if size != 4 || off+4 > len(buf) {
			return nil, 0, errors.New("mmdb invalid float")
		}
		bits := binary.BigEndian.Uint32(buf[off : off+4])
		return float64(math.Float32frombits(bits)), off + 4, nil
	case mmdbTypeUint16, mmdbTypeUint32, mmdbTypeUint64:
		if size > 8 || off+size > len(buf) {
			return nil, 0, errors.New("mmdb invalid uint")
		}
		var v uint64
		for i := 0; i < size; i++ {
			v = (v << 8) | uint64(buf[off+i])
		}
		return v, off + size, nil
	case mmdbTypeInt32:
		if size > 4 || off+size > len(buf) {
			return nil, 0, errors.New("mmdb invalid int32")
		}
		var v int32
		if size > 0 {
			var uv uint32
			for i := 0; i < size; i++ {
				uv = (uv << 8) | uint32(buf[off+i])
			}
			v = int32(uv)
		}
		return v, off + size, nil
	case mmdbTypeUint128:
		if size > 16 || off+size > len(buf) {
			return nil, 0, errors.New("mmdb invalid uint128")
		}
		out := make([]byte, 16)
		copy(out[16-size:], buf[off:off+size])
		return out, off + size, nil
	case mmdbTypeMap:
		m := make(map[string]any, size)
		for i := 0; i < size; i++ {
			kRaw, nextOff, err := decodeValue(buf, off, depth+1)
			if err != nil {
				return nil, 0, err
			}
			key, ok := kRaw.(string)
			if !ok {
				return nil, 0, fmt.Errorf("mmdb map key is %T, expected string", kRaw)
			}
			val, nextOff2, err := decodeValue(buf, nextOff, depth+1)
			if err != nil {
				return nil, 0, err
			}
			m[key] = val
			off = nextOff2
		}
		return m, off, nil
	case mmdbTypeArray:
		arr := make([]any, 0, size)
		for i := 0; i < size; i++ {
			val, nextOff, err := decodeValue(buf, off, depth+1)
			if err != nil {
				return nil, 0, err
			}
			arr = append(arr, val)
			off = nextOff
		}
		return arr, off, nil
	default:
		return nil, 0, fmt.Errorf("unsupported mmdb type %d", typeNum)
	}
}

func asUint64(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint64:
		return x, true
	case int32:
		if x >= 0 {
			return uint64(x), true
		}
	}
	return 0, false
}

func asFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	}
	return 0, false
}

