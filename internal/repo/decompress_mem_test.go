package repo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"strings"
	"testing"
)

// A tiny compressed file can declare a huge window or dictionary, and the
// decoder would allocate it whatever maxBytes says. These fixtures declare
// sizes above maxDecoderWindow but within the libraries' own defaults
// (zstd 512 MiB, xz 128 MiB), so they only fail with rpmguard's cap (M2
// review).

// zstdHugeWindow is a valid zstd frame that declares a 256 MiB window and
// holds one empty raw block.
func zstdHugeWindow() []byte {
	return []byte{
		0x28, 0xb5, 0x2f, 0xfd, // magic
		0x00,             // frame header: no single segment, no checksum, no content size
		18 << 3,          // window descriptor: 1 << (10+18) = 256 MiB
		0x01, 0x00, 0x00, // last block, raw, size 0
	}
}

// xzHugeDict re-encodes data as xz and patches the LZMA2 dictionary size in
// the block header to 96 MiB, fixing the header CRC.
func xzHugeDict(t *testing.T, data []byte) []byte {
	t.Helper()
	b := xzBytes(t, data)
	const streamHeader = 12
	size := (int(b[streamHeader]) + 1) * 4
	hdr := b[streamHeader : streamHeader+size]
	i := bytes.Index(hdr, []byte{0x21, 0x01}) // LZMA2 filter ID, 1 property byte
	if i < 0 {
		t.Fatalf("no LZMA2 filter in block header % x", hdr)
	}
	hdr[i+2] = 29 // dictionary code 29: 3 << 25 = 96 MiB
	binary.LittleEndian.PutUint32(hdr[size-4:], crc32.ChecksumIEEE(hdr[:size-4]))
	return b
}

func TestDecompressDecoderMemoryCap(t *testing.T) {
	for name, in := range map[string][]byte{
		"repodata/x-primary.xml.zst": zstdHugeWindow(),
		"repodata/x-primary.xml.xz":  xzHugeDict(t, []byte(strings.Repeat("<metadata/>", 10))),
	} {
		rc, err := Decompress(bytes.NewReader(in), name, 1<<20)
		if err == nil {
			_, err = io.ReadAll(rc)
			_ = rc.Close()
		}
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: error = %v, want ErrUnsupported: the oversized window is refused", name, err)
		}
	}
}
